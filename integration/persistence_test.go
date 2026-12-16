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
	cfg := laraveltest.Config()
	cfg.Database.URL = "sqlite:" + path
	app, err := laravel.New(laravel.Options{
		Config: cfg, Env: config.NewEnv(nil),
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{importer.New()},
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
	ms := append([]db.Migration{{Name: "create_products", Run: createProducts}}, migrations.All...)
	migrator := db.Migrator{DB: db.From(ctx), Migrations: ms}
	if _, err := migrator.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := migrator.Migrate(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	src := readertest.New(product("0007", "12,50", "2"))
	run, err := importer.Stage(ctx, identity(), catalogMapper(t), src, catalogTarget("magaza-1", "acme", 1))
	if err != nil {
		t.Fatal(err)
	}
	return run.ID()
}

func TestApprovalAfterProcessRestart(t *testing.T) {
	if id := os.Getenv("IMPORTER_TEST_REOPEN_ID"); id != "" {
		app := fileApp(t, os.Getenv("IMPORTER_TEST_REOPEN_DB"))
		defer app.Close()
		ctx := app.Context(t.Context())
		run, err := importer.OpenRun(ctx, id, identity(), catalogMapper(t), catalogTarget("magaza-1", "acme", 2))
		if err != nil {
			t.Fatal(err)
		}
		if applied, err := run.Apply(ctx); err != nil || applied.Written != 1 {
			t.Fatal(applied, err)
		}
		return
	}
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	id := stageOnDisk(t, path)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestApprovalAfterProcessRestart$")
	cmd.Env = append(os.Environ(), "IMPORTER_TEST_REOPEN_ID="+id, "IMPORTER_TEST_REOPEN_DB="+path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("approval process: %v\n%s", err, output)
	}
	app := fileApp(t, path)
	defer app.Close()
	ctx = app.Context(ctx)
	run, err := importer.OpenRun(ctx, id, identity(), catalogMapper(t), catalogTarget("magaza-1", "acme", 1))
	if err != nil {
		t.Fatal(err)
	}
	info, err := run.Info(ctx)
	if err != nil || info.State != "applied" || info.Applied.Written != 1 {
		t.Fatal(info, err)
	}
	amount, err := db.SelectOne[int64](ctx, "select price_minor from products where sku=?", "0007")
	if err != nil || amount != 1250 {
		t.Fatal(amount, err)
	}
}

func TestTwoApplicationsRaceToApprove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.sqlite")
	id := stageOnDisk(t, path)
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		app := fileApp(t, path)
		defer app.Close()
		ctx := app.Context(t.Context())
		run, err := importer.OpenRun(ctx, id, identity(), catalogMapper(t), catalogTarget("magaza-1", "acme", 1))
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			_, err := run.Apply(ctx)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	if second != nil || !errors.Is(first, importer.ErrPlanUsed) {
		t.Fatalf("approvals: %v, %v", first, second)
	}
}
