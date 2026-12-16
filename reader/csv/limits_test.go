package csv_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/icansemiz/laravel-go-importer/reader/csv"
)

func TestExactByteLimitsAndReadAhead(t *testing.T) {
	for _, test := range []struct {
		data  string
		limit int64
		rows  int
	}{
		{"a", 1, 0},
		{"a\n1\n2\n3", 2, 3},
		{"\uFEFFa,b\r\n1,2\r\n3,4\r\n", 5, 2},
		{"a\n\"ç\nç\"\n", 8, 1},
		{"a\n\n1\n2", 3, 2},
		{"a\n" + strings.Repeat("x\n", 5000) + strings.Repeat("z", 4097), 4097, 5001},
	} {
		for _, input := range []io.Reader{strings.NewReader(test.data), iotest.OneByteReader(strings.NewReader(test.data))} {
			src := open(t, input, csv.Options{MaxBytes: int64(len(test.data)), MaxRecordBytes: test.limit})
			for i := 1; i <= test.rows; i++ {
				row, err := src.Next(t.Context())
				if err != nil || row.Position.Number != int64(i) {
					t.Fatalf("limit %d row %d: %+v, %v", test.limit, i, row, err)
				}
			}
			if _, err := src.Next(t.Context()); err != io.EOF {
				t.Fatalf("limit %d: %v", test.limit, err)
			}
			src.Close()
		}
	}
}

func TestLimitsNeverTurnTruncationIntoSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		opts       csv.Options
		good       int
		want       error
	}{
		{"complete record at file boundary", "a\n1\n2\n", csv.Options{MaxBytes: 4}, 1, csv.ErrInputTooLarge},
		{"inside final field", "a\n123", csv.Options{MaxBytes: 4}, 0, csv.ErrInputTooLarge},
		{"BOM counts", "\uFEFFa\n1", csv.Options{MaxBytes: 5}, 0, csv.ErrInputTooLarge},
		{"record without newline", "a\n12345", csv.Options{MaxRecordBytes: 4}, 0, csv.ErrRecordTooLarge},
		{"record with CRLF", "a\n123\r\n", csv.Options{MaxRecordBytes: 4}, 0, csv.ErrRecordTooLarge},
		{"multibyte multiline", "a\n\"ç\nç\"\n", csv.Options{MaxRecordBytes: 7}, 0, csv.ErrRecordTooLarge},
		{"skipped line", "a\n\n12\n", csv.Options{MaxRecordBytes: 3}, 0, csv.ErrRecordTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := open(t, strings.NewReader(tc.data), tc.opts)
			defer src.Close()
			for range tc.good {
				if _, err := src.Next(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := src.Next(t.Context()); !errors.Is(err, tc.want) || got.Fields != nil {
				t.Fatalf("row=%v err=%v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestHugeQuotedRecordStopsAtTheLimit(t *testing.T) {
	const header = "a\n"
	const limit = 128
	data := header + "\"" + strings.Repeat("secret\n", 10000)
	input := strings.NewReader(data)
	src := open(t, input, csv.Options{MaxRecordBytes: limit})
	defer src.Close()
	if _, err := src.Next(t.Context()); !errors.Is(err, csv.ErrRecordTooLarge) {
		t.Fatal(err)
	}
	if n := len(data) - input.Len(); n > len(header)+limit+1 {
		t.Fatalf("read %d bytes", n)
	}
}

type cancelOnRead struct {
	io.Reader
	cancel context.CancelFunc
}

func (s cancelOnRead) Read(p []byte) (int, error) {
	s.cancel()
	return s.Reader.Read(p)
}

func TestCanceledDuringMultilineRecord(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input := io.MultiReader(strings.NewReader("a\n\"line 1\n"), cancelOnRead{strings.NewReader("line 2\n"), cancel}, strings.NewReader("line 3\"\n"))
	src := open(t, input, csv.Options{})
	defer src.Close()
	if got, err := src.Next(ctx); !errors.Is(err, context.Canceled) || got.Fields != nil {
		t.Fatal(got, err)
	}
}
