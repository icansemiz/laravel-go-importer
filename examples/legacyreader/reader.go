// Package legacyreader adapts a headerless, three-column supplier feed.
package legacyreader

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/icansemiz/laravel-go-importer/reader"
)

// Reader consumes one kod|fiyat|stok record per line.
type Reader struct {
	lines *bufio.Scanner
	line  int64
}

var _ reader.Reader = (*Reader)(nil)

// New borrows the stream. Its owner is responsible for closing it.
func New(input io.Reader) *Reader {
	return &Reader{lines: bufio.NewScanner(input)}
}

// Next keeps all fields as text, including leading zeros and empty values.
func (r *Reader) Next(ctx context.Context) (reader.Record, error) {
	if r.lines == nil {
		return reader.Record{}, io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		return reader.Record{}, err
	}
	if !r.lines.Scan() {
		if err := r.lines.Err(); err != nil {
			return reader.Record{}, fmt.Errorf("legacyreader: line %d: %w", r.line+1, err)
		}
		return reader.Record{}, io.EOF
	}

	r.line++
	line := r.lines.Text()
	parts := strings.SplitN(line, "|", 4)
	if len(parts) != 3 || !utf8.ValidString(line) {
		return reader.Record{}, fmt.Errorf("legacyreader: line %d: expected three UTF-8 fields", r.line)
	}
	return reader.Record{
		Position: reader.Position{Number: r.line, Line: r.line},
		Fields: map[string]reader.Value{
			"kod":   {Raw: parts[0]},
			"fiyat": {Raw: parts[1]},
			"stok":  {Raw: parts[2]},
		},
	}, nil
}

// Close releases the scanner and leaves the caller's stream open.
func (r *Reader) Close() error {
	r.lines = nil
	return nil
}
