package integration_test

import (
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/db"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func identity() importer.Identity {
	return importer.Identity{Scope: "magaza-1/acme", Profile: "products", Version: "v1", Target: "catalog"}
}

func TestDurableCatalog(t *testing.T) {
	for _, size := range []int{1, 2, 500} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			client, rows := catalog(t)
			ctx := client.Context()
			other := db.Values{"store_id": "magaza-2", "supplier_id": "acme", "sku": "A-01", "price_minor": 99, "stock": 3}
			if err := db.Table("products").Insert(ctx, other); err != nil {
				t.Fatal(err)
			}
			mapper, target := catalogMapper(t), catalogTarget("magaza-1", "acme", size)
			src := readertest.New(rows...)
			run, err := importer.Stage(ctx, identity(), mapper, src, target)
			if err != nil {
				t.Fatal(err)
			}
			if src.CloseCalls != 1 {
				t.Fatal("reader not closed exactly once")
			}
			client.AssertDatabaseCount("importer_rows", 5)
			client.AssertDatabaseCount("products", 4)
			for _, p := range initialProducts() {
				client.AssertDatabaseHas("products", p)
			}

			saved, err := importer.OpenRun(ctx, run.ID(), identity(), mapper, target)
			if err != nil {
				t.Fatal(err)
			}
			info, err := saved.Info(ctx)
			want := importer.Summary{Read: 6, New: 1, Changed: 1, Unchanged: 1, Rejected: 3}
			if err != nil || info.State != "ready" || info.Summary != want || len(info.SourceHash) != 64 || info.Applied.Remaining != 2 {
				t.Fatalf("info=%+v err=%v", info, err)
			}
			first, err := saved.Changes(ctx, 0, 1)
			if err != nil || len(first) != 1 || first[0].Key != "A-01" || !slices.Equal(first[0].Fields, []string{"price_minor"}) || first[0].Before.PriceMinor != 12950 {
				t.Fatalf("first=%+v err=%v", first, err)
			}
			second, err := saved.Changes(ctx, first[0].Position.Number, math.MaxInt)
			if err != nil || len(second) != 1 || second[0].Key != "0007" || !second[0].New {
				t.Fatalf("second=%+v err=%v", second, err)
			}
			rejected, err := saved.Errors(ctx, 0, 3)
			if err != nil || len(rejected) != 3 || rejected[0].Issues[0].Code != "invalid_stock" || rejected[1].Issues[0].Code != "duplicate_key" || rejected[2].Issues[0].Code != "duplicate_key" {
				t.Fatalf("rejected=%+v err=%v", rejected, err)
			}
			if _, err := saved.Apply(ctx); !errors.Is(err, importer.ErrRejectedRows) {
				t.Fatalf("strict approval: %v", err)
			}
			if done, err := saved.Committed(ctx, 0, 10); err != nil || len(done) != 0 {
				t.Fatal(done, err)
			}
			rows[0].Fields["price"] = reader.Value{Raw: "0,00"}
			applied, err := saved.ApplyValid(ctx)
			if err != nil || applied != (importer.Applied{Written: 2}) {
				t.Fatalf("applied=%+v err=%v", applied, err)
			}
			client.AssertDatabaseCount("products", 5)
			client.AssertDatabaseHas("products", other)
			client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "stock": 8, "price_minor": 13950})
			client.AssertDatabaseHas("products", db.Values{"sku": "0007", "stock": 3, "price_minor": 2490})
			client.AssertDatabaseHas("products", initialProducts()[2])
			if _, err := run.ApplyValid(ctx); !errors.Is(err, importer.ErrPlanUsed) {
				t.Fatal(err)
			}
			done, err := run.Committed(ctx, 1, 1)
			if err != nil || len(done) != 1 || done[0].Key != "0007" {
				t.Fatal(done, err)
			}
			rows[0] = product("A-01", "139,50", "8")
			again, err := importer.Stage(ctx, identity(), mapper, readertest.New(rows...), target)
			if err != nil {
				t.Fatal(err)
			}
			same, err := again.Info(ctx)
			if err != nil || same.SourceHash != info.SourceHash || same.Summary != (importer.Summary{Read: 6, Unchanged: 3, Rejected: 3}) {
				t.Fatal(same, err)
			}
			if result, err := again.ApplyValid(ctx); err != nil || result.Written != 0 {
				t.Fatal(result, err)
			}
		})
	}
}

func TestSavedPreviewChecksScopeRevisionAndExpiry(t *testing.T) {
	client, rows := catalog(t)
	client.Freeze()
	ctx := client.Context()
	target := catalogTarget("magaza-1", "acme", 1)
	mapper := catalogMapper(t)
	run, err := importer.Stage(ctx, identity(), mapper, readertest.New(rows...), target)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"scope", "version", "profile", "target", "mapping"} {
		id := identity()
		m := mapper
		switch field {
		case "scope":
			id.Scope = "magaza-2/acme"
		case "version":
			id.Version = "v2"
		case "profile":
			id.Profile = "users"
		case "target":
			id.Target = "archive"
		case "mapping":
			m, err = productProfile().Bind(map[string]string{"new_code": "sku", "price": "price_minor", "quantity": "stock"})
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := importer.OpenRun(ctx, run.ID(), id, m, target); !errors.Is(err, importer.ErrRunUnavailable) {
			t.Errorf("accepted changed %s: %v", field, err)
		}
	}
	client.Command("importer:prune").AssertSuccessful().AssertOutputContains("Removed 0")
	client.Travel(24 * time.Hour)
	if _, err := run.ApplyValid(ctx); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := run.Errors(ctx, 0, 50); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	client.Command("importer:prune").AssertSuccessful().AssertOutputContains("Removed 1")
	client.AssertDatabaseCount("importer_rows", 0)
	client.AssertDatabaseCount("importer_runs", 0)
}

func TestDurableFailureRollsBackTargetAndCursorTogether(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	target := catalogTarget("magaza-1", "acme", 1)
	write := target.Write
	stop := errors.New("failure after target write")
	target.Write = func(tx context.Context, changes []importer.Change[productInput, string]) error {
		if err := write(tx, changes); err != nil {
			return err
		}
		if changes[0].Key == "0007" {
			return stop
		}
		return nil
	}
	run, err := importer.Stage(ctx, identity(), catalogMapper(t), readertest.New(rows[:2]...), target)
	if err != nil {
		t.Fatal(err)
	}
	result, err := run.Apply(ctx)
	if !errors.Is(err, stop) || result != (importer.Applied{Written: 1, Remaining: 1}) {
		t.Fatal(result, err)
	}
	info, err := run.Info(ctx)
	if err != nil || info.State != "failed" || info.Applied != result || info.LastRecord != 1 || info.FailedBatch != 1 {
		t.Fatal(info, err)
	}
	done, err := run.Committed(ctx, 0, 100)
	if err != nil || len(done) != 1 || done[0].Key != "A-01" {
		t.Fatal(done, err)
	}
	client.AssertDatabaseCount("products", 3)
	client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "price_minor": 13950})
	if _, err := run.Apply(ctx); !errors.Is(err, importer.ErrPlanUsed) {
		t.Fatal(err)
	}
}

func TestAbortedStageNeverPublishes(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	src := readertest.New(rows...)
	src.CloseErr = io.ErrUnexpectedEOF
	target := catalogTarget("magaza-1", "acme", 1)
	target.Load = func(context.Context, []string) (map[string]productInput, error) {
		t.Fatal("read target before clean EOF and close")
		return nil, nil
	}
	run, err := importer.Stage(ctx, identity(), catalogMapper(t), src, target)
	if run != nil || !errors.Is(err, io.ErrUnexpectedEOF) || src.CloseCalls != 1 {
		t.Fatal(run, err)
	}
	client.AssertDatabaseCount("importer_runs", 0)
	client.AssertDatabaseCount("importer_rows", 0)
}
