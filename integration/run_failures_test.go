package integration_test

import (
	"context"
	"errors"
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
	target := catalogTarget("magaza-1", "acme", 1)
	mapper := catalogMapper(t)
	for client, lifetime := range map[*laraveltest.Client]time.Duration{one: 5 * time.Minute, two: time.Hour} {
		client.Freeze()
		ctx := client.Context()
		run, err := importer.Stage(ctx, identity(), mapper, readertest.New(), target)
		if err != nil {
			t.Fatal(err)
		}
		info, err := run.Info(ctx)
		if err != nil || info.Summary != (importer.Summary{}) || info.ExpiresAt.Sub(info.UpdatedAt) != lifetime {
			t.Fatal(info, err)
		}
		if _, err := run.Apply(ctx); err != nil {
			t.Fatal(err)
		}
		client.Travel(lifetime)
		if n, err := importer.Prune(ctx); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
}

func TestSavedPreviewGuards(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	target := catalogTarget("magaza-1", "acme", 1)
	mapper := catalogMapper(t)
	if _, err := importer.Stage(ctx, identity(), mapper, nil, target); err == nil {
		t.Fatal("missing source accepted")
	}
	src := readertest.New(rows...)
	if _, err := importer.Stage(ctx, importer.Identity{}, mapper, src, target); err == nil || src.CloseCalls != 1 {
		t.Fatal(src.CloseCalls, err)
	}
	if _, err := importer.OpenRun(ctx, "unknown", identity(), nil, target); err == nil {
		t.Fatal("unbound mapper accepted")
	}

	target.Write = nil
	run, err := importer.Stage(ctx, identity(), mapper, readertest.New(rows...), target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.ApplyValid(ctx); err == nil {
		t.Fatal("read-only run accepted")
	}
	profile := productProfile()
	profile["stock"] = profile["stock"].Default(reader.Value{Raw: "1"})
	other, err := profile.Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.OpenRun(ctx, run.ID(), identity(), other, target); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	another, _ := catalog(t)
	if _, err := run.Changes(another.Context(), 0, 1); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := run.Committed(another.Context(), 0, 1); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
}

func execute(t *testing.T, ctx context.Context, query string) {
	t.Helper()
	if _, err := db.Exec(ctx, query); err != nil {
		t.Fatal(err)
	}
}

func TestStageStorageFailuresNeverPublish(t *testing.T) {
	for _, test := range []struct {
		name, sql string
		batch     int
	}{
		{"start", "create trigger stop before insert on importer_runs begin select raise(abort,'start'); end", 1},
		{"full batch", "create trigger stop before insert on importer_rows begin select raise(abort,'full'); end", 1},
		{"last batch", "create trigger stop before insert on importer_rows begin select raise(abort,'tail'); end", 3},
		{"lost input", "create trigger stop after insert on importer_rows begin delete from importer_rows; end", 1},
		{"empty input snapshot", "create trigger stop after insert on importer_rows begin update importer_rows set payload='null'; end", 1},
		{"unreadable input", "create trigger stop after insert on importer_rows begin update importer_rows set payload='invalid'; end", 1},
		{"target unavailable", "drop table products", 1},
		{"report", "create trigger stop before insert on importer_rows when new.kind='change' begin select raise(abort,'change'); end", 1},
		{"publish", "create trigger stop before delete on importer_rows when old.kind='input' and exists(select 1 from importer_runs) begin select raise(abort,'publish'); end", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, rows := catalog(t)
			ctx := client.Context()
			execute(t, ctx, test.sql)
			src := readertest.New(rows[:2]...)
			run, err := importer.Stage(ctx, identity(), catalogMapper(t), src, catalogTarget("magaza-1", "acme", test.batch))
			if run != nil || err == nil || src.CloseCalls != 1 {
				t.Fatal(run, err, src.CloseCalls)
			}
			client.AssertDatabaseCount("importer_runs", 0)
			client.AssertDatabaseCount("importer_rows", 0)
		})
	}
}

func TestApplyFailsClosed(t *testing.T) {
	for _, test := range []struct {
		name, sql string
		want      error
	}{
		{"target conflict", "update products set stock=9 where sku='A-01'", importer.ErrTargetChanged},
		{"missing report", "delete from importer_rows where record_no=2", nil},
		{"unreadable report", "update importer_rows set payload='invalid' where record_no=2", nil},
		{"unavailable report", "drop table importer_rows", nil},
		{"claim failure", "create trigger stop before update of state on importer_runs begin select raise(abort,'claim'); end", nil},
		{"lost claim", "create trigger stop before update of state on importer_runs begin select raise(ignore); end", importer.ErrPlanUsed},
		{"cursor failure", "create trigger stop before update of written on importer_runs begin select raise(abort,'advance'); end", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, rows := catalog(t)
			ctx := client.Context()
			run, err := importer.Stage(ctx, identity(), catalogMapper(t), readertest.New(rows[:2]...), catalogTarget("magaza-1", "acme", 2))
			if err != nil {
				t.Fatal(err)
			}
			execute(t, ctx, test.sql)
			result, err := run.Apply(ctx)
			if err == nil || (test.want != nil && !errors.Is(err, test.want)) || result != (importer.Applied{Remaining: 2}) {
				t.Fatal(result, err)
			}
			client.AssertDatabaseCount("products", 3)
			client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "price_minor": 12950})
			client.AssertDatabaseHas("importer_runs", db.Values{"written": 0, "last_record": 0})
			if test.want == importer.ErrTargetChanged {
				client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "stock": 9})
			}
		})
	}
}

func TestPruneProtectsActiveRuns(t *testing.T) {
	client, rows := catalog(t)
	client.Command("list").AssertSuccessful().AssertOutputContains("Remove expired import previews and reports")
	client.Freeze()
	ctx := client.Context()
	target := catalogTarget("magaza-1", "acme", 1)
	mapper := catalogMapper(t)
	for _, state := range []string{"reading", "applying", "ready", "applied", "failed"} {
		run, err := importer.Stage(ctx, identity(), mapper, readertest.New(rows[0]), target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(ctx, "update importer_runs set state=? where run_id=?", state, run.ID()); err != nil {
			t.Fatal(err)
		}
	}
	client.Travel(24 * time.Hour)
	execute(t, ctx, "create trigger stop before delete on importer_runs begin select raise(abort,'blocked'); end")
	if n, err := importer.Prune(ctx); err == nil || n != 0 {
		t.Fatal(n, err)
	}
	execute(t, ctx, "drop trigger stop")
	if n, err := importer.Prune(ctx); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	client.AssertDatabaseCount("importer_runs", 2)
	client.AssertDatabaseCount("importer_rows", 2)
	client.AssertDatabaseHas("importer_runs", db.Values{"state": "reading"})
	client.AssertDatabaseHas("importer_runs", db.Values{"state": "applying"})
	execute(t, ctx, "drop table importer_rows")
	execute(t, ctx, "drop table importer_runs")
	if _, err := importer.Prune(ctx); err == nil {
		t.Fatal("missing migrations ignored")
	}
	if _, err := importer.OpenRun(ctx, "missing", identity(), mapper, target); err == nil || errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
}

type cancelOnClose struct {
	*readertest.Reader
	cancel context.CancelFunc
}

func (s cancelOnClose) Close() error {
	s.cancel()
	return s.Reader.Close()
}

func TestCancellationDuringStageCleansUp(t *testing.T) {
	client, rows := catalog(t)
	ctx, cancel := context.WithCancel(client.Context())
	defer cancel()
	src := cancelOnClose{readertest.New(rows...), cancel}
	run, err := importer.Stage(ctx, identity(), catalogMapper(t), src, catalogTarget("magaza-1", "acme", 1))
	if run != nil || !errors.Is(err, context.Canceled) || src.CloseCalls != 1 {
		t.Fatal(run, err)
	}
	client.AssertDatabaseCount("importer_runs", 0)
	client.AssertDatabaseCount("importer_rows", 0)
}

func TestChangedKeyFunctionCannotRedirectWrites(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	target := catalogTarget("magaza-1", "acme", 2)
	mapper := catalogMapper(t)
	run, err := importer.Stage(ctx, identity(), mapper, readertest.New(rows[:2]...), target)
	if err != nil {
		t.Fatal(err)
	}
	target.Key = func(p productInput) (string, bool) { return "other-" + p.SKU, true }
	reopened, err := importer.OpenRun(ctx, run.ID(), identity(), mapper, target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Apply(ctx); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	client.AssertDatabaseCount("products", 3)
	client.AssertDatabaseHas("products", initialProducts()[0])
}
