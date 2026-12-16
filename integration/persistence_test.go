package integration_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/migrations"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func fileApp(t testing.TB, path string) *laravel.App {
	t.Helper()
	return databaseApp(t, "sqlite:"+path, sqlite.Driver, nil)
}

func databaseApp(t testing.TB, url string, driver db.Driver, listen db.Listener) *laravel.App {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.Database.URL = url
	app, err := laravel.New(laravel.Options{
		Config: cfg, Env: config.NewEnv(nil),
		Drivers: []db.Driver{driver}, QueryListener: listen, Packages: []laravel.Package{importer.New()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func stageOnDisk(t *testing.T, path string) string {
	t.Helper()
	app := fileApp(t, path)
	defer app.Close()
	ctx := app.Context(t.Context())
	migrator := db.Migrator{DB: db.From(ctx), Migrations: migrations.All}
	if _, err := migrator.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := migrator.Migrate(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	run, err := importer.Stage(ctx, scope, readertest.New(product("0007", "12,50", "2")))
	if err != nil {
		t.Fatal(err)
	}
	return run.ID()
}

func TestPrepareAfterProcessRestart(t *testing.T) {
	if id := os.Getenv("IMPORTER_TEST_REOPEN_ID"); id != "" {
		app := fileApp(t, os.Getenv("IMPORTER_TEST_REOPEN_DB"))
		defer app.Close()
		ctx := app.Context(t.Context())
		run, err := importer.OpenRun(ctx, id, scope)
		if err != nil {
			t.Fatal(err)
		}
		report, err := importer.Prepare(ctx, run, catalogMapper(t))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(os.Getenv("IMPORTER_TEST_REPORT"), []byte(report.ID()), 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.sqlite")
	file := filepath.Join(dir, "report.txt")
	id := stageOnDisk(t, path)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPrepareAfterProcessRestart$")
	cmd.Env = append(os.Environ(), "IMPORTER_TEST_REOPEN_ID="+id, "IMPORTER_TEST_REOPEN_DB="+path, "IMPORTER_TEST_REPORT="+file)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prepare process: %v\\n%s", err, output)
	}
	app := fileApp(t, path)
	defer app.Close()
	ctx = app.Context(ctx)
	run, err := importer.OpenRun(ctx, id, scope)
	if err != nil {
		t.Fatal(err)
	}
	rid, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.OpenReport[productInput](ctx, run, string(rid))
	if err != nil {
		t.Fatal(err)
	}
	page, err := report.Rows(ctx, 0, 1)
	if err != nil || len(page) != 1 || page[0].Value.PriceMinor != 1250 {
		t.Fatal(page, err)
	}
}

func TestConcurrentReportsAreIndependent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.sqlite")
	id := stageOnDisk(t, path)
	start := make(chan struct{})
	type outcome struct {
		id  string
		err error
	}
	results := make(chan outcome, 2)
	mapper := catalogMapper(t)
	for range 2 {
		app := fileApp(t, path)
		defer app.Close()
		ctx := app.Context(t.Context())
		run, err := importer.OpenRun(ctx, id, scope)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			report, err := importer.Prepare(ctx, run, mapper)
			if err != nil {
				results <- outcome{err: err}
				return
			}
			results <- outcome{id: report.ID()}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || a.id == b.id {
		t.Fatal(a, b)
	}
}

func TestUpgradePreservesLegacyRowsWithoutReopeningThem(t *testing.T) {
	app := fileApp(t, filepath.Join(t.TempDir(), "upgrade.sqlite"))
	defer app.Close()
	ctx := app.Context(t.Context())
	mgr := db.Migrator{DB: db.From(ctx), Migrations: migrations.All[:2]}
	if _, err := mgr.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("importer_runs").Insert(ctx, db.Values{
		"run_id": "old", "scope_hash": "old", "binding_hash": "old", "profile_name": "test", "profile_version": "1",
		"target_name": "catalog", "state": "ready", "updated_ns": 1, "expires_ns": 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("importer_rows").Insert(ctx, db.Values{
		"run_id": "old", "kind": "change", "record_no": 1, "key_hash": "", "payload": "legacy",
	}); err != nil {
		t.Fatal(err)
	}
	mgr.Migrations = migrations.All
	if n, err := mgr.Migrate(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if payload, err := db.SelectOne[string](ctx, "select payload from importer_rows where run_id='old'"); err != nil || payload != "legacy" {
		t.Fatal(payload, err)
	}
	if _, err := importer.OpenRun(ctx, "old", scope); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := importer.Stage(ctx, scope, readertest.New(product("0007", "12,50", "2"))); err != nil {
		t.Fatal(err)
	}
	if n, err := importer.Prune(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestUpgradeFailsOnMissingBaseSchema(t *testing.T) {
	app := fileApp(t, filepath.Join(t.TempDir(), "missing.sqlite"))
	defer app.Close()
	ctx := app.Context(t.Context())
	mgr := db.Migrator{DB: db.From(ctx), Migrations: migrations.All[2:3]}
	if _, err := mgr.Migrate(ctx); err == nil {
		t.Fatal("unexpected success")
	}
}
