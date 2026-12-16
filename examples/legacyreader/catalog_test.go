package legacyreader_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"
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
		Migrations: []db.Migration{{Name: "create_products", Run: func(ctx context.Context) error {
			return schema.Create(ctx, "products", func(table *schema.Blueprint) {
				table.String("sku").Primary()
				table.BigInteger("price_minor")
				table.BigInteger("stock")
			})
		}}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase)
}

// The example isolates one store per database. Run.ApplyValid supplies the transaction context.
func catalogTarget() importer.Target[productInput, string] {
	return importer.Target[productInput, string]{
		BatchSize: 1,
		Key:       func(p productInput) (string, bool) { return p.SKU, p.SKU != "" },
		Load: func(ctx context.Context, keys []string) (map[string]productInput, error) {
			rows, err := db.Select[productInput](ctx, "select sku, price_minor, stock from products where sku in (?)", db.In(keys))
			if err != nil {
				return nil, err
			}
			found := make(map[string]productInput, len(rows))
			for _, p := range rows {
				found[p.SKU] = p
			}
			return found, nil
		},
		Write: func(ctx context.Context, changes []importer.Change[productInput, string]) error {
			for _, change := range changes {
				var result sql.Result
				var err error
				if change.New {
					result, err = db.Exec(ctx, `insert into products (sku, price_minor, stock)
						values (?, ?, ?) on conflict(sku) do nothing`, change.Key, change.After.PriceMinor, change.After.Stock)
				} else {
					result, err = db.Exec(ctx, `update products set price_minor=?, stock=?
						where sku=? and price_minor=? and stock=?`, change.After.PriceMinor, change.After.Stock, change.Key, change.Before.PriceMinor, change.Before.Stock)
				}
				if err != nil {
					return err
				}
				n, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if n != 1 {
					return importer.ErrTargetChanged
				}
			}
			return nil
		},
	}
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

var identity = importer.Identity{Scope: "store-1/acme", Target: "catalog", Profile: "products", Version: "v1"}

func TestCatalog(t *testing.T) {
	client := newCatalog(t)
	ctx := client.Context()
	if err := db.Table("products").Insert(ctx,
		db.Values{"sku": "A-01", "price_minor": 12950, "stock": 8},
		db.Values{"sku": "C-03", "price_minor": 4500, "stock": 2},
		db.Values{"sku": "Z-99", "price_minor": 9000, "stock": 7},
	); err != nil {
		t.Fatal(err)
	}

	profile := productProfile()
	memory, err := profile.Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := profile.Bind(map[string]string{"kod": "sku", "fiyat": "price_minor", "stok": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	target := catalogTarget()
	for pass, want := range []importer.Summary{
		{Read: 6, New: 1, Changed: 1, Unchanged: 1, Rejected: 3},
		{Read: 6, Unchanged: 3, Rejected: 3},
	} {
		plan, err := importer.Preview(ctx, memory, memoryFeed(), target)
		if err != nil {
			t.Fatal(err)
		}
		src := legacyreader.New(strings.NewReader(feed))
		run, err := importer.Stage(ctx, identity, legacy, src, target)
		if err != nil {
			t.Fatal(err)
		}
		info, err := run.Info(ctx)
		if err != nil || info.Summary != want || plan.Summary() != want {
			t.Fatalf("pass %d: stored=%+v memory=%+v err=%v", pass+1, info.Summary, plan.Summary(), err)
		}
		compareReports(t, ctx, plan, run)
		if _, err := run.Apply(ctx); !errors.Is(err, importer.ErrRejectedRows) {
			t.Fatal(err)
		}
		if pass == 0 {
			client.AssertDatabaseCount("products", 3)
			client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "price_minor": 12950})
		}
		applied, err := run.ApplyValid(ctx)
		if err != nil || applied != (importer.Applied{Written: want.New + want.Changed}) {
			t.Fatal(applied, err)
		}
		got, err := db.Select[productInput](ctx, "select sku, price_minor, stock from products order by sku")
		if err != nil || !slices.Equal(got, []productInput{
			{"0007", 2490, 3}, {"A-01", 13950, 8}, {"C-03", 4500, 2}, {"Z-99", 9000, 7},
		}) {
			t.Fatal(got, err)
		}
	}
}

func compareReports(t *testing.T, ctx context.Context, plan *importer.Plan[productInput, string], run *importer.Run[productInput, string]) {
	t.Helper()
	changes, err := run.Changes(ctx, 0, 6)
	if err != nil {
		t.Fatal(err)
	}
	want := plan.Changes(0, 6)
	if len(changes) != len(want) {
		t.Fatalf("changes=%+v, want %+v", changes, want)
	}
	for i, change := range changes {
		want[i].Position.Line = want[i].Position.Number
		if !reflect.DeepEqual(change, want[i]) {
			t.Fatalf("change=%+v, want %+v", change, want[i])
		}
	}

	issues, err := run.Errors(ctx, 0, 6)
	reference := plan.Errors(0, 6)
	if err != nil || len(issues) != 3 || len(reference) != 3 {
		t.Fatal(issues, err)
	}
	for i, code := range []string{"invalid_stock", "duplicate_key", "duplicate_key"} {
		row := issues[i]
		if row.Position.Number != int64(i+4) || row.Position.Line != row.Position.Number ||
			len(row.Issues) != 1 || row.Issues[0].Code != code ||
			len(reference[i].Issues) != 1 || reference[i].Issues[0].Code != code || reference[i].Position.Number != row.Position.Number {
			t.Fatal(row, reference[i])
		}
	}
	if issues[0].Issues[0].Source != "stok" {
		t.Fatal(issues[0])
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
	mapper, err := productProfile().Bind(map[string]string{"kod": "sku", "fiyat": "price_minor", "stok": "stock"})
	if err != nil {
		t.Fatal(err)
	}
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
			run, err := importer.Stage(client.Context(), identity, mapper, src, catalogTarget())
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
			client.AssertDatabaseCount("products", 0)
		})
	}
}
