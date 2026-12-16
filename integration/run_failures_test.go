package integration_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
	"github.com/icansemiz/laravel-go-importer/transform"
)

func TestRetentionBelongsToEachApplication(t *testing.T) {
	app, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(map[string]string{"IMPORTER_RETENTION": "0s"}),
		Packages: []laravel.Package{importer.New()},
	})
	if app != nil {
		defer app.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "IMPORTER_RETENTION") {
		t.Fatal(err)
	}

	create := func(pkg laravel.Package) *laraveltest.Client {
		return laraveltest.New(t, laravel.Options{
			Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{pkg},
		}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:", "IMPORTER_RETENTION": "5m"}), laraveltest.RefreshDatabase)
	}
	one := create(importer.New())
	two := create(importer.New(func(c *importer.Config) { c.Retention = time.Hour }))

	for client, lifetime := range map[*laraveltest.Client]time.Duration{one: 5 * time.Minute, two: time.Hour} {
		client.Freeze()
		ctx := client.Context()
		run, err := importer.Stage(ctx, scope, readertest.New())
		if err != nil {
			t.Fatal(err)
		}
		info, err := run.Info(ctx)
		if err != nil || info.Read != 0 || info.ExpiresAt.Sub(info.UpdatedAt) != lifetime {
			t.Fatal(info, err)
		}
		if _, err := importer.Prepare(ctx, run, catalogMapper(t)); err != nil {
			t.Fatal(err)
		}
		client.Travel(lifetime)
		if n, err := importer.Prune(ctx); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	}
}

func TestInvalidStageAndPreparationOptions(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	if _, err := importer.Stage(ctx, scope, nil); err == nil {
		t.Fatal("missing source")
	}
	for _, invalid := range []string{" ", strings.Repeat("X", 256), "\xff"} {
		src := readertest.New()
		if _, err := importer.Stage(ctx, invalid, src); err == nil || src.CloseCalls != 1 {
			t.Fatal(invalid, err)
		}
		if _, err := importer.OpenRun(ctx, "id", invalid); err == nil {
			t.Fatal(invalid)
		}
	}
	run, err := importer.Stage(ctx, scope, readertest.New(rows...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Prepare[productInput](ctx, run, nil); err == nil {
		t.Fatal("nil profile")
	}
	m := catalogMapper(t)
	if _, err := importer.Prepare(ctx, nil, m); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	for _, opts := range [][]importer.PrepareOption{
		{importer.Unique()}, {importer.Unique("unknown")}, {importer.Unique("sku", "sku")},
		{importer.Unique("sku"), importer.Unique("stock")},
	} {
		if _, err := importer.Prepare(ctx, run, m, opts...); err == nil {
			t.Fatal("invalid option", opts)
		}
	}
	client.AssertDatabaseCount("importer_runs", 1)
}

func TestStageErrorsLeaveNoPartialSource(t *testing.T) {
	for _, test := range []struct {
		name, trigger string
		bad           reader.Record
		closeError    bool
	}{
		{"read failure", "", reader.Record{Fields: map[string]reader.Value{"x": {Kind: 255}}}, false},
		{"invalid utf8", "", reader.Record{Fields: map[string]reader.Value{"x": {Raw: "\xff"}}}, false},
		{"invalid path", "", reader.Record{Position: reader.Position{Path: "\xff"}}, false},
		{"close failure", "", reader.Record{}, true},
		{"start", "before insert on importer_runs begin select raise(abort,'stop');end", reader.Record{}, false},
		{"row", "before insert on importer_rows begin select raise(abort,'stop');end", reader.Record{}, false},
		{"lost row", "after insert on importer_rows begin delete from importer_rows;end", reader.Record{}, false},
		{"publish", "before update on importer_runs when new.state='ready' begin select raise(abort,'stop');end", reader.Record{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, _ := catalog(t)
			ctx := client.Context()
			if test.trigger != "" {
				if _, err := db.Exec(ctx, "create trigger fail "+test.trigger); err != nil {
					t.Fatal(err)
				}
			}
			src := readertest.New(test.bad)
			if test.closeError {
				src.CloseErr = io.ErrUnexpectedEOF
			}
			if run, err := importer.Stage(ctx, scope, src); err == nil || run != nil || src.CloseCalls != 1 {
				t.Fatal(run, err, src.CloseCalls)
			}
			client.AssertDatabaseCount("importer_runs", 0)
			client.AssertDatabaseCount("importer_rows", 0)
		})
	}
}

func TestFailedPreparationPreservesSourceAndPreviousReport(t *testing.T) {
	for _, trigger := range []string{
		"before insert on importer_runs", "before insert on importer_rows", "before update on importer_rows when new.is_duplicate=1", "before update on importer_runs when new.state='ready'",
	} {
		t.Run(trigger, func(t *testing.T) {
			c, rows := catalog(t)
			ctx := c.Context()
			src, err := importer.Stage(ctx, scope, readertest.New(rows...))
			if err != nil {
				t.Fatal(err)
			}
			m := catalogMapper(t)
			prior, err := importer.Prepare(ctx, src, m)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, "create trigger fail "+trigger+" begin select raise(abort,'stop');end"); err != nil {
				t.Fatal(err)
			}
			if report, err := importer.Prepare(ctx, src, m, importer.Unique("sku")); err == nil || report != nil {
				t.Fatal(report, err)
			}
			c.AssertDatabaseCount("importer_runs", 2)
			c.AssertDatabaseCount("importer_rows", 12)
			if page, err := prior.Rows(ctx, 0, 10); err != nil || len(page) != 6 {
				t.Fatal(page, err)
			}
			if raw, err := src.Rows(ctx, 0, 10); err != nil || len(raw) != 6 {
				t.Fatal(raw, err)
			}
		})
	}
}

func TestDamagedRowsAreNotPublishedAsComplete(t *testing.T) {
	for _, statement := range []string{"delete from importer_rows where run_id=?", "update importer_rows set payload='null' where run_id=?"} {
		c, rows := catalog(t)
		ctx := c.Context()
		src, err := importer.Stage(ctx, scope, readertest.New(rows...))
		if err != nil {
			t.Fatal(err)
		}
		m := catalogMapper(t)
		report, err := importer.Prepare(ctx, src, m)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{report.ID(), src.ID()} {
			if _, err := db.Exec(ctx, statement, id); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := report.Rows(ctx, 0, 1); err == nil {
			t.Fatal("bad report")
		}
		if _, err := importer.Prepare(ctx, src, m); err == nil {
			t.Fatal("bad source")
		}
		c.AssertDatabaseCount("importer_runs", 2)
	}
}

func TestIncompleteTablesReturnErrors(t *testing.T) {
	c, rows := catalog(t)
	ctx := c.Context()
	run, err := importer.Stage(ctx, scope, readertest.New(rows...))
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, catalogMapper(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "drop table importer_rows"); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Rows(ctx, 0, 1); err == nil {
		t.Fatal("missing raw rows")
	}
	if _, err := report.Rows(ctx, 0, 1); err == nil {
		t.Fatal("missing results")
	}
	if _, err := db.Exec(ctx, "drop table importer_runs"); err != nil {
		t.Fatal(err)
	}
	if _, err := run.Info(ctx); err == nil {
		t.Fatal("missing metadata")
	}
	if _, err := importer.Prune(ctx); err == nil {
		t.Fatal("missing metadata")
	}
}

func TestReportBindingAndPruneFailure(t *testing.T) {
	c, rows := catalog(t)
	ctx := c.Context()
	run, err := importer.Stage(ctx, scope, readertest.New(rows...))
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, catalogMapper(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "update importer_runs set source_id='' where run_id=?", report.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := report.Summary(ctx); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "create trigger fail before delete on importer_runs begin select raise(abort,'stop');end"); err != nil {
		t.Fatal(err)
	}
	c.Travel(25 * time.Hour)
	if n, err := importer.Prune(ctx); n != 0 || err == nil {
		t.Fatal(n, err)
	}
	c.AssertDatabaseCount("importer_runs", 2)
}

func TestExpiryDuringPreparation(t *testing.T) {
	c, rows := catalog(t)
	c.Freeze()
	ctx := c.Context()
	run, err := importer.Stage(ctx, scope, readertest.New(rows[0]))
	if err != nil {
		t.Fatal(err)
	}
	profile := productProfile()
	profile["sku"] = importer.Assign(transform.String(), func(p *productInput, v string) { p.SKU = v; c.Travel(25 * time.Hour) })
	m, err := profile.Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Prepare(ctx, run, m); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	c.AssertDatabaseCount("importer_runs", 1)
	c.AssertDatabaseCount("importer_rows", 1)
}

type cancelAtPage struct {
	reader.Reader
	cancel context.CancelFunc
}

func (s cancelAtPage) Next(ctx context.Context) (reader.Record, error) {
	r, err := s.Reader.Next(ctx)
	if r.Position.Number == 501 {
		s.cancel()
	}
	return r, err
}

func TestCancelAfterPageRemovesEveryStagedRow(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver}, Packages: []laravel.Package{importer.New()},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase)
	ctx, cancel := context.WithCancel(client.Context())
	defer cancel()
	src := &generatedCatalog{size: 600}
	if _, err := importer.Stage(ctx, scope, cancelAtPage{src, cancel}); !errors.Is(err, context.Canceled) || !src.closed {
		t.Fatal(err)
	}
	client.AssertDatabaseCount("importer_rows", 0)
	client.AssertDatabaseCount("importer_runs", 0)
	if _, err := db.Exec(client.Context(), "create trigger fail before insert on importer_rows when new.record_no=245 begin select raise(abort,'stop');end"); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Stage(client.Context(), scope, &generatedCatalog{size: 600}); err == nil {
		t.Fatal("incomplete page published")
	}
	client.AssertDatabaseCount("importer_rows", 0)
	client.AssertDatabaseCount("importer_runs", 0)
}
