package integration_test

import (
	"context"
	"maps"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func createProducts(ctx context.Context) error {
	return schema.Create(ctx, "products", func(table *schema.Blueprint) {
		table.ID()
		table.String("store_id")
		table.String("supplier_id")
		table.String("sku")
		table.Integer("price_minor")
		table.Integer("stock")
		table.Unique("store_id", "supplier_id", "sku")
	})
}

func catalog(t *testing.T, with ...laraveltest.Option) (*laraveltest.Client, []reader.Record) {
	t.Helper()
	options := []laraveltest.Option{
		laraveltest.Env(map[string]string{
			"DATABASE_URL":         "sqlite::memory:",
			"IMPORTER_MAX_RECORDS": "6",
		}),
		laraveltest.RefreshDatabase,
	}
	client := laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: []db.Migration{{Name: "create_products", Run: createProducts}},
		Packages:   []laravel.Package{importer.New()},
	}, append(options, with...)...)
	ctx := client.Context()

	products := initialProducts()
	if err := db.Table("products").Insert(ctx, products...); err != nil {
		t.Fatal(err)
	}
	return client, []reader.Record{
		product("A-01", "139,50", "8"),
		product("0007", "24,90", "3"),
		product("C-03", "45,00", "2"),
		product("D-04", "15,00", "-1"),
		product("E-05", "30,00", "4"),
		product("E-05", "32,00", "4"),
	}
}

func TestReadCatalogDoesNotWriteProducts(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()

	src := readertest.New(rows...)
	before := totalChanges(t, ctx)
	var got []reader.Record
	err := importer.From(ctx).Read(ctx, src, func(row reader.Record) error {
		got = append(got, row)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(rows) || src.CloseCalls != 1 {
		t.Fatalf("got %d records and %d closes, want 6 and 1", len(got), src.CloseCalls)
	}
	for i, row := range got {
		if row.Position.Number != int64(i+1) || !maps.Equal(row.Fields, rows[i].Fields) {
			t.Errorf("record %d changed during reading: %+v", i+1, row)
		}
	}
	assertUnchanged(t, client, before)
}

func initialProducts() []db.Values {
	return []db.Values{
		{"store_id": "magaza-1", "supplier_id": "acme", "sku": "A-01", "price_minor": 12950, "stock": 8},
		{"store_id": "magaza-1", "supplier_id": "acme", "sku": "C-03", "price_minor": 4500, "stock": 2},
		{"store_id": "magaza-1", "supplier_id": "acme", "sku": "Z-99", "price_minor": 9000, "stock": 7},
	}
}

func assertUnchanged(t *testing.T, client *laraveltest.Client, before int64) {
	t.Helper()
	ctx := client.Context()
	if changes := totalChanges(t, ctx) - before; changes != 0 {
		t.Errorf("reading wrote %d rows", changes)
	}
	products := initialProducts()
	client.AssertDatabaseCount("products", len(products))
	for _, product := range products {
		client.AssertDatabaseHas("products", product)
	}
}

func product(code, price, quantity string) reader.Record {
	return reader.Record{Fields: map[string]reader.Value{
		"code": {Raw: code}, "price": {Raw: price}, "quantity": {Raw: quantity},
	}}
}

// The test transaction pins the connection so even a no-op UPDATE is visible.
func totalChanges(t *testing.T, ctx context.Context) int64 {
	t.Helper()
	n, err := db.SelectOne[int64](ctx, "select total_changes()")
	if err != nil {
		t.Fatal(err)
	}
	return n
}
