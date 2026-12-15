package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"testing"

	"go.laravel.com/db"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func catalogMapper(t *testing.T) *importer.Mapper[productInput] {
	t.Helper()
	mapper, err := productProfile().Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	return mapper
}

// Each target is scoped to one store and supplier. The source supplies only the SKU.
func catalogTarget(store, supplier string, size int) importer.Target[productInput, string] {
	return importer.Target[productInput, string]{
		BatchSize: size,
		Key:       func(p productInput) (string, bool) { return p.SKU, p.SKU != "" },
		Load: func(ctx context.Context, keys []string) (map[string]productInput, error) {
			rows, err := db.Select[productInput](ctx,
				"select sku, price_minor, stock from products where store_id = ? and supplier_id = ? and sku in (?)",
				store, supplier, db.In(keys))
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
			return db.Transaction(ctx, func(tx context.Context) error {
				for _, change := range changes {
					var result sql.Result
					var err error
					if change.New {
						result, err = db.Exec(tx, `insert into products (store_id,supplier_id,sku,price_minor,stock)
                            values (?,?,?,?,?) on conflict(store_id,supplier_id,sku) do nothing`,
							store, supplier, change.Key, change.After.PriceMinor, change.After.Stock)
					} else {
						result, err = db.Exec(tx, `update products set price_minor=?, stock=?
                            where store_id=? and supplier_id=? and sku=? and price_minor=? and stock=?`,
							change.After.PriceMinor, change.After.Stock, store, supplier, change.Key, change.Before.PriceMinor, change.Before.Stock)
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
			})
		},
	}
}

func TestCatalogPreviewAndApply(t *testing.T) {
	for _, size := range []int{1, 2, 500} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			client, rows := catalog(t)
			ctx := client.Context()
			mapper := catalogMapper(t)
			target := catalogTarget("magaza-1", "acme", size)
			before := totalChanges(t, ctx)
			plan, err := importer.Preview(ctx, mapper, readertest.New(rows...), target)
			if err != nil {
				t.Fatal(err)
			}
			want := importer.Summary{Read: 6, New: 1, Changed: 1, Unchanged: 1, Rejected: 3}
			if plan.Summary() != want {
				t.Fatalf("summary=%+v", plan.Summary())
			}
			assertUnchanged(t, client, before)
			first := plan.Changes(0, 1)
			if len(first) != 1 || first[0].New || first[0].Key != "A-01" || first[0].Before.PriceMinor != 12950 ||
				first[0].After.PriceMinor != 13950 || !slices.Equal(first[0].Fields, []string{"price_minor"}) {
				t.Fatalf("first page=%+v", first)
			}
			next := plan.Changes(first[0].Position.Number, 1)
			if len(next) != 1 || !next[0].New || next[0].Key != "0007" || next[0].After.PriceMinor != 2490 || len(plan.Changes(2, 10)) != 0 {
				t.Fatalf("next page=%+v", next)
			}
			issues := plan.Errors(0, 2)
			if len(issues) != 2 || issues[0].Position.Number != 4 || issues[0].Issues[0].Code != "invalid_stock" ||
				issues[1].Position.Number != 5 || issues[1].Issues[0].Code != "duplicate_key" {
				t.Fatalf("errors=%+v", issues)
			}
			last := plan.Errors(issues[1].Position.Number, 10)
			if len(last) != 1 || last[0].Position.Number != 6 || last[0].Issues[0].Code != "duplicate_key" {
				t.Fatalf("last=%+v", last)
			}
			first[0].Fields[0] = "tampered"
			first[0].After.PriceMinor = -1
			issues[0].Issues[0].Code = "tampered"
			if plan.Changes(0, 1)[0].Fields[0] != "price_minor" || plan.Errors(0, 1)[0].Issues[0].Code != "invalid_stock" {
				t.Fatal("report mutated the approved plan")
			}
			if _, err := plan.Apply(ctx); !errors.Is(err, importer.ErrRejectedRows) {
				t.Fatalf("strict approval: %v", err)
			}
			assertUnchanged(t, client, before)
			result, err := plan.ApplyValid(ctx)
			if err != nil || result != (importer.Applied{Written: 2}) || totalChanges(t, ctx)-before != 2 {
				t.Fatalf("apply=%+v err=%v", result, err)
			}
			client.AssertDatabaseCount("products", 4)
			client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "price_minor": 13950, "stock": 8})
			client.AssertDatabaseHas("products", db.Values{"sku": "0007", "price_minor": 2490, "stock": 3})
			client.AssertDatabaseHas("products", initialProducts()[2])
			again, err := importer.Preview(ctx, mapper, readertest.New(rows...), target)
			if err != nil {
				t.Fatal(err)
			}
			if again.Summary() != (importer.Summary{Read: 6, Unchanged: 3, Rejected: 3}) {
				t.Fatalf("repeat=%+v", again.Summary())
			}
			result, err = again.ApplyValid(ctx)
			if err != nil || result.Written != 0 || totalChanges(t, ctx)-before != 2 {
				t.Fatalf("repeat apply=%+v err=%v", result, err)
			}
		})
	}
}

func TestCatalogConflictAndScope(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	other := db.Values{"store_id": "magaza-2", "supplier_id": "acme", "sku": "A-01", "price_minor": 17, "stock": 1}
	if err := db.Table("products").Insert(ctx, other); err != nil {
		t.Fatal(err)
	}
	plan, err := importer.Preview(ctx, catalogMapper(t), readertest.New(rows[:2]...), catalogTarget("magaza-1", "acme", 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "update products set stock=0 where store_id=? and sku=?", "magaza-1", "A-01"); err != nil {
		t.Fatal(err)
	}
	result, err := plan.Apply(ctx)
	if !errors.Is(err, importer.ErrTargetChanged) || result != (importer.Applied{Remaining: 2}) {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	client.AssertDatabaseCount("products", 4)
	client.AssertDatabaseHas("products", other)
	client.AssertDatabaseHas("products", db.Values{"store_id": "magaza-1", "sku": "A-01", "stock": 0, "price_minor": 12950})
}

func TestChangeBetweenRecheckAndCommitRollsBackWholeBatch(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	target := catalogTarget("magaza-1", "acme", 2)
	write := target.Write
	target.Write = func(ctx context.Context, batch []importer.Change[productInput, string]) error {
		// Simulate another writer claiming the second key after the last read.
		if err := db.Table("products").Insert(ctx, db.Values{"store_id": "magaza-1", "supplier_id": "acme", "sku": "0007", "price_minor": 50, "stock": 12}); err != nil {
			return err
		}
		return write(ctx, batch)
	}
	plan, err := importer.Preview(ctx, catalogMapper(t), readertest.New(rows[:2]...), target)
	if err != nil {
		t.Fatal(err)
	}
	result, err := plan.Apply(ctx)
	if !errors.Is(err, importer.ErrTargetChanged) || result.Written != 0 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	client.AssertDatabaseHas("products", initialProducts()[0])
	client.AssertDatabaseHas("products", db.Values{"sku": "0007", "price_minor": 50, "stock": 12})
}
