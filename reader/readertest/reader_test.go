package readertest_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func TestPreservesSourceValues(t *testing.T) {
	row := reader.Record{
		Position: reader.Position{Line: 3, Path: "sheet1"},
		Fields: map[string]reader.Value{
			"code":    {Raw: "0007"},
			"empty":   {},
			"null":    {Kind: reader.Null},
			"zero":    {Kind: reader.Number, Raw: "0"},
			"precise": {Kind: reader.Number, Raw: "9007199254740993.99"},
			"active":  {Kind: reader.Boolean, Raw: "false"},
		},
	}
	src := readertest.New(row, row)
	if err := readertest.Check(t.Context(), src, row, row); err != nil {
		t.Fatal(err)
	}
	if src.CloseCalls != 1 {
		t.Fatalf("closed %d times", src.CloseCalls)
	}
	if _, err := src.Next(t.Context()); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("read after close: %v", err)
	}
}

func TestFixtureOwnershipAndCancellation(t *testing.T) {
	fields := map[string]reader.Value{"code": {Raw: "0007"}}
	src := readertest.New(reader.Record{Fields: fields}, reader.Record{Fields: fields})
	defer src.Close()
	delete(fields, "code")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := src.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read: %v", err)
	}
	for number := int64(1); number <= 2; number++ {
		row, err := src.Next(t.Context())
		if err != nil || row.Position.Number != number || row.Fields["code"].Raw != "0007" {
			t.Fatalf("record %d: %+v, %v", number, row, err)
		}
		delete(row.Fields, "code")
	}
}

func TestCheckRejectsUnexpectedOutput(t *testing.T) {
	row := reader.Record{Fields: map[string]reader.Value{"empty": {}}}
	for _, test := range []struct {
		name string
		src  *readertest.Reader
		want []reader.Record
	}{
		{"short", readertest.New(), []reader.Record{row}},
		{"extra", readertest.New(row), nil},
		{"missing empty field", readertest.New(reader.Record{}), []reader.Record{row}},
		{"wrong location", readertest.New(reader.Record{Position: reader.Position{Line: 10}}), []reader.Record{row}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := readertest.Check(t.Context(), test.src, test.want...); err == nil || test.src.CloseCalls != 1 {
				t.Fatalf("closes=%d err=%v", test.src.CloseCalls, err)
			}
		})
	}
}

func TestCheckPreservesTerminalErrors(t *testing.T) {
	src := readertest.New()
	src.Err = io.ErrUnexpectedEOF
	src.CloseErr = errors.New("close failed")
	err := readertest.Check(t.Context(), src)
	if !errors.Is(err, src.Err) || !errors.Is(err, src.CloseErr) || src.CloseCalls != 1 {
		t.Fatalf("closes=%d err=%v", src.CloseCalls, err)
	}
}

type corruptReader struct {
	*readertest.Reader
	last      reader.Record
	dataAtEOF bool
}

func (r *corruptReader) Next(ctx context.Context) (reader.Record, error) {
	row, err := r.Reader.Next(ctx)
	if err == io.EOF {
		if r.dataAtEOF {
			return r.last, err
		}
		delete(r.last.Fields, "code")
	}
	r.last = row
	return row, err
}

func TestCheckRejectsCorruptEndOfStream(t *testing.T) {
	row := reader.Record{Fields: map[string]reader.Value{"code": {Raw: "0007"}}}
	for _, dataAtEOF := range []bool{false, true} {
		src := &corruptReader{Reader: readertest.New(row), dataAtEOF: dataAtEOF}
		if err := readertest.Check(t.Context(), src, row); err == nil || src.CloseCalls != 1 {
			t.Fatalf("closes=%d err=%v", src.CloseCalls, err)
		}
	}
}
