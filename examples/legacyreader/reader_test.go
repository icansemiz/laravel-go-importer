package legacyreader_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"example.com/legacyreader"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func TestReaderContract(t *testing.T) {
	if err := readertest.Check(t.Context(), legacyreader.New(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	input := iotest.OneByteReader(strings.NewReader("0007|24,90|0\r\nÜ-02||-1"))
	src := legacyreader.New(input)
	err := readertest.Check(t.Context(), src,
		reader.Record{
			Position: reader.Position{Line: 1},
			Fields:   map[string]reader.Value{"kod": {Raw: "0007"}, "fiyat": {Raw: "24,90"}, "stok": {Raw: "0"}},
		},
		reader.Record{
			Position: reader.Position{Line: 2},
			Fields:   map[string]reader.Value{"kod": {Raw: "Ü-02"}, "fiyat": {}, "stok": {Raw: "-1"}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Next(t.Context()); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("after close: %v", err)
	}
}

func TestCancellationDoesNotConsumeARecord(t *testing.T) {
	src := legacyreader.New(strings.NewReader("A|1|0\nB|2|3\n"))
	defer src.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := src.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	first, err := src.Next(t.Context())
	if err != nil || first.Position.Number != 1 || first.Fields["kod"].Raw != "A" {
		t.Fatal(first, err)
	}
	first.Fields["kod"] = reader.Value{Raw: "changed"}
	second, err := src.Next(t.Context())
	if err != nil || second.Position.Number != 2 || second.Fields["kod"].Raw != "B" || first.Fields["kod"].Raw != "changed" {
		t.Fatal(first, second, err)
	}
}

func TestMalformedLineReturnsNoRecord(t *testing.T) {
	for name, line := range map[string]string{
		"blank":          "",
		"missing column": "private|1",
		"extra column":   "private|1|2|3",
		"invalid UTF-8":  "private|1|\xff",
		"oversized":      "private|1|" + strings.Repeat("x", bufio.MaxScanTokenSize),
	} {
		t.Run(name, func(t *testing.T) {
			src := legacyreader.New(strings.NewReader("ok|1|2\n" + line + "\n"))
			defer src.Close()
			if _, err := src.Next(t.Context()); err != nil {
				t.Fatal(err)
			}
			row, err := src.Next(t.Context())
			if err == nil || !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "private") || row.Fields != nil || row.Position != (reader.Position{}) {
				t.Fatal(row, err)
			}
		})
	}
}

func TestSourceFailureIsNotEOF(t *testing.T) {
	src := legacyreader.New(iotest.ErrReader(io.ErrUnexpectedEOF))
	defer src.Close()
	if _, err := src.Next(t.Context()); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}
