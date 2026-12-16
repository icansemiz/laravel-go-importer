// Package csv streams UTF-8 CSV with a header into importer records.
package csv

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/icansemiz/laravel-go-importer/reader"
)

var (
	// ErrHeader indicates a missing header row or invalid column names.
	ErrHeader = errors.New("csv: invalid header")
	// ErrInvalidUTF8 indicates invalid UTF-8 in a header or data field.
	ErrInvalidUTF8 = errors.New("csv: invalid UTF-8")
	// ErrInputTooLarge indicates that the stream exceeded MaxBytes.
	ErrInputTooLarge = errors.New("csv: input byte limit exceeded")
	// ErrRecordTooLarge indicates that one logical record exceeded MaxRecordBytes.
	ErrRecordTooLarge = errors.New("csv: record byte limit exceeded")
	// ErrTooManyColumns indicates that the header exceeded MaxColumns.
	ErrTooManyColumns = errors.New("csv: column limit exceeded")
)

// Options configures one stream. The zero value reads comma-separated input.
type Options struct {
	// Delimiter is a single rune. Zero selects a comma.
	Delimiter rune
	// RequiredHeaders are matched exactly after trimming the file's header names.
	RequiredHeaders []string
	// MaxBytes includes the optional UTF-8 BOM. Zero allows any input size.
	MaxBytes int64
	// MaxRecordBytes includes line endings and skipped blank lines since the
	// previous record. It also applies to the header. Zero selects 1 MiB.
	MaxRecordBytes int64
	// MaxColumns limits the header width. Zero selects 1024.
	MaxColumns int
}

// Reader borrows its input and returns independent records in source order.
type Reader struct {
	parser   *csv.Reader
	input    *input
	headers  []string
	number   int64
	terminal error
}

var _ reader.Reader = (*Reader)(nil)

// New consumes and validates the header. The caller retains ownership of src,
// including when construction fails.
func New(ctx context.Context, src io.Reader, opts Options) (*Reader, error) {
	if src == nil {
		return nil, errors.New("csv: missing input")
	}
	if opts.MaxBytes < 0 || opts.MaxRecordBytes < 0 || opts.MaxColumns < 0 {
		return nil, errors.New("csv: limits cannot be negative")
	}
	if opts.MaxBytes == 0 {
		opts.MaxBytes = math.MaxInt64
	}
	if opts.MaxRecordBytes == 0 {
		opts.MaxRecordBytes = 1 << 20
	}
	if opts.MaxColumns == 0 {
		opts.MaxColumns = 1024
	}
	if opts.Delimiter == 0 {
		opts.Delimiter = ','
	}
	if !utf8.ValidRune(opts.Delimiter) || strings.ContainsRune("\r\n\"\uFFFD", opts.Delimiter) {
		return nil, errors.New("csv: invalid delimiter")
	}

	in := &input{src: src, ctx: ctx, total: opts.MaxBytes}
	buf := bufio.NewReader(in)
	if err := in.skipBOM(buf); err != nil {
		return nil, err
	}
	in.record = opts.MaxRecordBytes - int64(buf.Buffered())
	if in.record < 0 {
		return nil, ErrRecordTooLarge
	}
	parser := csv.NewReader(buf)
	parser.Comma = opts.Delimiter
	parser.ReuseRecord = true
	r := &Reader{parser: parser, input: in}
	names, err := r.read(ctx)
	if err == io.EOF {
		return nil, fmt.Errorf("%w: missing header row", ErrHeader)
	}
	if err != nil {
		return nil, fmt.Errorf("csv: read header: %w", err)
	}
	if err := validateHeaders(names, opts); err != nil {
		return nil, err
	}
	r.headers = slices.Clone(names)
	return r, nil
}

func validateHeaders(names []string, opts Options) error {
	if len(names) > opts.MaxColumns {
		return ErrTooManyColumns
	}
	seen := make(map[string]bool, len(names))
	for i, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.ContainsRune(raw, '\uFEFF') {
			return fmt.Errorf("%w: invalid name in column %d", ErrHeader, i+1)
		}
		if seen[name] {
			return fmt.Errorf("%w: duplicate name in column %d", ErrHeader, i+1)
		}
		seen[name] = true
		names[i] = name
	}
	for _, name := range opts.RequiredHeaders {
		if !seen[name] {
			return fmt.Errorf("%w: missing required column %q", ErrHeader, name)
		}
	}
	return nil
}

// Headers returns a copy of the validated names in file order.
func (r *Reader) Headers() []string { return slices.Clone(r.headers) }

// Next returns the next data record. Its Number excludes the header and its
// Line points at the first physical line, even for multiline fields.
func (r *Reader) Next(ctx context.Context) (reader.Record, error) {
	if r.parser == nil {
		return reader.Record{}, io.ErrClosedPipe
	}
	if r.terminal != nil {
		return reader.Record{}, r.terminal
	}
	if err := ctx.Err(); err != nil {
		return reader.Record{}, err
	}
	values, err := r.read(ctx)
	if err != nil {
		r.terminal = err
		return reader.Record{}, err
	}
	line, _ := r.parser.FieldPos(0)
	r.number++
	fields := make(map[string]reader.Value, len(values))
	for i, v := range values {
		fields[r.headers[i]] = reader.Value{Raw: v}
	}
	return reader.Record{Position: reader.Position{Number: r.number, Line: int64(line)}, Fields: fields}, nil
}

func (r *Reader) read(ctx context.Context) ([]string, error) {
	r.input.ctx = ctx
	before := r.parser.InputOffset()
	values, err := r.parser.Read()
	r.input.ctx = nil
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	size := r.parser.InputOffset() - before
	// Credit only consumed bytes. Read-ahead stays charged to the next record.
	r.input.record += size
	for i, v := range values {
		if !utf8.ValidString(v) {
			line, column := r.parser.FieldPos(i)
			return nil, fmt.Errorf("%w at line %d, column %d", ErrInvalidUTF8, line, column)
		}
	}
	return values, nil
}

// Close releases parser buffers without closing the supplied stream.
func (r *Reader) Close() error {
	*r = Reader{}
	return nil
}
