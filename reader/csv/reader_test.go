package csv_test

import (
	"context"
	stdcsv "encoding/csv"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/csv"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func open(t *testing.T, input io.Reader, opts csv.Options) *csv.Reader {
	t.Helper()
	src, err := csv.New(t.Context(), input, opts)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestReaderContract(t *testing.T) {
	data := "\uFEFF\"Ürün Kodu\"; fiyat ;Açıklama;adet\r\n" +
		"0007;24,90;\"kırmızı; \"\"özel\"\"\r\nikinci satır\";0\r\n" +
		"\r\n" +
		"A-01;0,00;  metin  ;"
	src := open(t, iotest.OneByteReader(strings.NewReader(data)), csv.Options{Delimiter: ';', RequiredHeaders: []string{"adet", "Ürün Kodu", "fiyat"}})
	want := []string{"Ürün Kodu", "fiyat", "Açıklama", "adet"}
	names := src.Headers()
	if !slices.Equal(names, want) {
		t.Fatal(names)
	}
	names[0] = "changed"
	if !slices.Equal(src.Headers(), want) {
		t.Fatal("headers exposed to caller")
	}
	err := readertest.Check(t.Context(), src,
		reader.Record{
			Position: reader.Position{Line: 2},
			Fields: map[string]reader.Value{
				"Ürün Kodu": {Raw: "0007"}, "fiyat": {Raw: "24,90"},
				"Açıklama": {Raw: "kırmızı; \"özel\"\nikinci satır"}, "adet": {Raw: "0"},
			},
		},
		reader.Record{
			Position: reader.Position{Line: 5},
			Fields: map[string]reader.Value{
				"Ürün Kodu": {Raw: "A-01"}, "fiyat": {Raw: "0,00"},
				"Açıklama": {Raw: "  metin  "}, "adet": {},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Next(t.Context()); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestDelimitersAndEmptyData(t *testing.T) {
	for _, delimiter := range []rune{',', '\t', '|', '§'} {
		sep := string(delimiter)
		data := "a" + sep + "b\n\"\"" + sep + "NULL\n"
		src := open(t, strings.NewReader(data), csv.Options{Delimiter: delimiter, MaxColumns: 2})
		row := reader.Record{Position: reader.Position{Line: 2}, Fields: map[string]reader.Value{"a": {}, "b": {Raw: "NULL"}}}
		if err := readertest.Check(t.Context(), src, row); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"a", "a,b\r\n", "\n\n\uFF21,b\n\n", "\uFEFFa,b"} {
		src := open(t, strings.NewReader(s), csv.Options{})
		if err := readertest.Check(t.Context(), src); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInvalidOptions(t *testing.T) {
	if src, err := csv.New(t.Context(), nil, csv.Options{}); err == nil || src != nil {
		t.Fatal("accepted nil input")
	}
	for _, opts := range []csv.Options{
		{Delimiter: '\n'}, {Delimiter: '\r'}, {Delimiter: '"'}, {Delimiter: '\uFFFD'}, {Delimiter: -1},
		{MaxBytes: -1}, {MaxRecordBytes: -1}, {MaxColumns: -1},
	} {
		input := strings.NewReader("a,b\n")
		if src, err := csv.New(t.Context(), input, opts); err == nil || src != nil || input.Len() != 4 {
			t.Fatal(opts, src, err)
		}
	}
}

func TestRejectInvalidHeaderBeforeImport(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		opts       csv.Options
		want       error
	}{
		{"empty", "", csv.Options{}, csv.ErrHeader},
		{"no fields", "\r\n\n", csv.Options{}, csv.ErrHeader},
		{"only BOM", "\uFEFF", csv.Options{}, csv.ErrHeader},
		{"empty name", "a,,c\n", csv.Options{}, csv.ErrHeader},
		{"spaces", "a,\"  \"\n", csv.Options{}, csv.ErrHeader},
		{"duplicate", "a, a \n", csv.Options{}, csv.ErrHeader},
		{"multiline", "a,\"b\nc\"\n", csv.Options{}, csv.ErrHeader},
		{"control", "a,b\x00\n", csv.Options{}, csv.ErrHeader},
		{"embedded BOM", "a,\uFEFFb\n", csv.Options{}, csv.ErrHeader},
		{"missing", "a,b\n", csv.Options{RequiredHeaders: []string{"A"}}, csv.ErrHeader},
		{"invalid encoding", "a,\xff\n", csv.Options{}, csv.ErrInvalidUTF8},
		{"truncated BOM", "\xef\xbb", csv.Options{}, csv.ErrInvalidUTF8},
		{"quote", "a,\"b", csv.Options{}, stdcsv.ErrQuote},
		{"columns", "a,b,c\n", csv.Options{MaxColumns: 2}, csv.ErrTooManyColumns},
		{"size", "ab,c\n", csv.Options{MaxRecordBytes: 4}, csv.ErrRecordTooLarge},
		{"unicode bytes", "\uFF21", csv.Options{MaxRecordBytes: 2}, csv.ErrRecordTooLarge},
		{"BOM bytes", "\uFEFFa\n", csv.Options{MaxBytes: 2}, csv.ErrInputTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, err := csv.New(t.Context(), strings.NewReader(tc.data), tc.opts)
			if src != nil || !errors.Is(err, tc.want) {
				t.Fatalf("src=%v err=%v, want %v", src, err, tc.want)
			}
		})
	}
}

func TestStructuralErrorsStopTheReader(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		want       error
	}{
		{"short", "private\n", stdcsv.ErrFieldCount},
		{"long", "private,2,3\n", stdcsv.ErrFieldCount},
		{"bare quote", "priv\"ate,2\n", stdcsv.ErrBareQuote},
		{"unclosed", "\"private\nmore,2", stdcsv.ErrQuote},
		{"invalid text", "private,\xff\n", csv.ErrInvalidUTF8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := open(t, strings.NewReader("a,b\n"+tc.data+"ok,1\n"), csv.Options{})
			defer src.Close()
			for range 2 {
				row, err := src.Next(t.Context())
				if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") || row.Position != (reader.Position{}) || row.Fields != nil {
					t.Fatalf("row=%+v err=%v", row, err)
				}
			}
		})
	}
}

type borrowed struct {
	io.Reader
	closed bool
}

func (b *borrowed) Close() error { b.closed = true; return nil }

func TestBorrowedStreamAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	input := strings.NewReader("a,b\n1,2\n")
	stream := &borrowed{Reader: input}
	if src, err := csv.New(ctx, stream, csv.Options{}); !errors.Is(err, context.Canceled) || src != nil || input.Len() != 8 || stream.closed {
		t.Fatal(src, err)
	}
	src := open(t, stream, csv.Options{})
	if _, err := src.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := src.Next(t.Context()); err != nil || got.Position.Number != 1 || got.Fields["a"].Raw != "1" {
		t.Fatal(got, err)
	}
	if err := src.Close(); err != nil || stream.closed {
		t.Fatal("closed caller input", err)
	}
}

func TestReadFailures(t *testing.T) {
	for _, prefix := range []string{"", "\xef", "abc"} {
		src, err := csv.New(t.Context(), io.MultiReader(strings.NewReader(prefix), iotest.ErrReader(io.ErrUnexpectedEOF)), csv.Options{})
		if src != nil || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(src, err)
		}
	}
	stream := io.MultiReader(strings.NewReader("a,b\n1,2\n"), iotest.ErrReader(io.ErrUnexpectedEOF))
	src := open(t, stream, csv.Options{})
	defer src.Close()
	if _, err := src.Next(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Next(t.Context()); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
}

func FuzzCSVRecord(f *testing.F) {
	f.Add("0007", "24,90")
	f.Add("Ürün", "iki\r\nsatır \"özel\"")
	f.Add("", "")
	f.Add("a,b", "\n")
	f.Fuzz(func(t *testing.T, code, notes string) {
		if len(code)+len(notes) > 64<<10 || !utf8.ValidString(code) || !utf8.ValidString(notes) {
			return
		}

		const header = "code,notes\n"
		var body strings.Builder
		writer := stdcsv.NewWriter(&body)
		if err := writer.Write([]string{code, notes}); err != nil {
			t.Fatal(err)
		}
		writer.Flush()
		if err := writer.Error(); err != nil {
			t.Fatal(err)
		}
		data := header + body.String()
		opts := csv.Options{MaxBytes: int64(len(data)), MaxRecordBytes: int64(max(len(header), body.Len()))}
		src := open(t, strings.NewReader(data), opts)
		want := reader.Record{Position: reader.Position{Line: 2}, Fields: map[string]reader.Value{
			"code":  {Raw: strings.ReplaceAll(code, "\r\n", "\n")},
			"notes": {Raw: strings.ReplaceAll(notes, "\r\n", "\n")},
		}}
		if err := readertest.Check(t.Context(), src, want); err != nil {
			t.Fatal(err)
		}

		if body.Len() > len(header) {
			opts.MaxRecordBytes--
			limited := open(t, strings.NewReader(data), opts)
			defer limited.Close()
			if _, err := limited.Next(t.Context()); !errors.Is(err, csv.ErrRecordTooLarge) {
				t.Fatalf("oversized record: %v", err)
			}
		}
	})
}
