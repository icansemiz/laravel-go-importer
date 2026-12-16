package legacyreader_test

import (
	"io"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	"example.com/legacyreader"
	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
	"github.com/icansemiz/laravel-go-importer/transform"
)

type productInput struct {
	SKU        string `json:"sku"`
	PriceMinor int64  `json:"price_minor"`
	Stock      int64  `json:"stock"`
}

func (p *productInput) Rules() validation.Rules {
	return validation.For(p,
		rule.Field(&p.SKU, rule.Required),
		rule.Field(&p.PriceMinor, rule.Min(0)),
		rule.Field(&p.Stock, rule.Min(0)),
	)
}

func productProfile() importer.Profile[productInput] {
	return importer.Profile[productInput]{
		"sku":         importer.Assign(transform.String(strings.TrimSpace), func(p *productInput, v string) { p.SKU = v }),
		"price_minor": importer.Assign(transform.MinorUnits(',', 2), func(p *productInput, v int64) { p.PriceMinor = v }),
		"stock":       importer.Assign(transform.Integer, func(p *productInput, v int64) { p.Stock = v }),
	}
}

func newCatalog(t *testing.T) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{importer.New()},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase)
}

const feed = `A-01|139,50|8
0007|24,90|3
C-03|45,00|2
D-04|15,00|-1
E-05|30,00|4
E-05|32,00|4
`

func memoryFeed() reader.Reader {
	product := func(code, price, quantity string) reader.Record {
		return reader.Record{Fields: map[string]reader.Value{
			"code": {Raw: code}, "price": {Raw: price}, "quantity": {Raw: quantity},
		}}
	}
	return readertest.New(
		product("A-01", "139,50", "8"), product("0007", "24,90", "3"),
		product("C-03", "45,00", "2"), product("D-04", "15,00", "-1"),
		product("E-05", "30,00", "4"), product("E-05", "32,00", "4"),
	)
}

func TestCatalog(t *testing.T) {
	c := newCatalog(t)
	ctx := c.Context()
	src := legacyreader.New(strings.NewReader(feed))
	run, err := importer.Stage(ctx, "store-1/acme", src)
	if err != nil {
		t.Fatal(err)
	}
	mapper, err := productProfile().Bind(map[string]string{"kod": "sku", "fiyat": "price_minor", "stok": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, mapper, importer.Unique("sku"))
	if err != nil {
		t.Fatal(err)
	}
	summary, err := report.Summary(ctx)
	if err != nil || summary != (importer.Summary{Read: 6, Valid: 5, Invalid: 1, Duplicates: 2}) {
		t.Fatal(summary, err)
	}
	rows, err := report.Rows(ctx, 0, 6)
	if err != nil || len(rows) != 6 {
		t.Fatal(rows, err)
	}
	memory, err := productProfile().Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	err = memory.Read(ctx, memoryFeed(), func(want importer.Result[productInput]) error {
		got := rows[want.Position.Number-1]
		if got.Position.Line != want.Position.Number || got.Value != want.Value || got.Duplicate != (want.Position.Number >= 5) || len(got.Issues) != len(want.Issues) {
			t.Fatal(got, want)
		}
		if len(got.Issues) > 0 && (got.Issues[0].Source != "stok" || got.Issues[0].Code != "invalid_stock") {
			t.Fatal(got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type borrowedStream struct {
	io.Reader
	closes int
}

func (s *borrowedStream) Close() error {
	s.closes++
	return nil
}

type watchedReader struct {
	reader.Reader
	closes int
}

func (s *watchedReader) Close() error {
	s.closes++
	return s.Reader.Close()
}

func TestStageOwnsTheReaderOnly(t *testing.T) {
	for _, test := range []struct {
		name, input string
		valid       bool
	}{
		{"complete", "0007|24,90|3", true},
		{"broken tail", "0007|24,90|3\nprivate|2", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := newCatalog(t)
			stream := &borrowedStream{Reader: strings.NewReader(test.input)}
			defer stream.Close()
			src := &watchedReader{Reader: legacyreader.New(stream)}
			run, err := importer.Stage(client.Context(), "store-1/acme", src)
			if (run != nil) != test.valid || (err == nil) != test.valid || src.closes != 1 || stream.closes != 0 {
				t.Fatal(run, err, src.closes, stream.closes)
			}
			if !test.valid {
				if !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "private") {
					t.Fatal(err)
				}
				client.AssertDatabaseCount("importer_runs", 0)
				client.AssertDatabaseCount("importer_rows", 0)
			}

		})
	}
}
