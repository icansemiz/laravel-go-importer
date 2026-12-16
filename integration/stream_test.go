package integration_test

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
	"testing"

	"go.laravel.com/db"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/migrations"
	"github.com/icansemiz/laravel-go-importer/reader"
)

// generatedCatalog never materializes the full input. The first and last
// records deliberately collide across the widest possible batch boundary.
type generatedCatalog struct {
	size, number int
	closed       bool
}

func (s *generatedCatalog) Next(ctx context.Context) (reader.Record, error) {
	if err := ctx.Err(); err != nil {
		return reader.Record{}, err
	}
	if s.number == s.size {
		return reader.Record{}, io.EOF
	}
	s.number++
	sku := strconv.Itoa(s.number)
	if s.number == s.size {
		sku = "1"
	}
	row := product(sku, "24,90", "2")
	row.Position.Number = int64(s.number)
	return row, nil
}

func (s *generatedCatalog) Close() error { s.closed = true; return nil }

func TestStageAcrossManyBatches(t *testing.T) {
	checkStagedCatalog(t, 1101)
}

func checkStagedCatalog(t testing.TB, n int) {
	t.Helper()
	app := fileApp(t, filepath.Join(t.TempDir(), "stream.sqlite"))
	defer app.Close()
	ctx := app.Context(t.Context())
	migrator := db.Migrator{DB: db.From(ctx), Migrations: migrations.All}
	if _, err := migrator.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	src := &generatedCatalog{size: n}
	target := catalogTarget("magaza-1", "acme", 0)
	requested := 0
	target.Load = func(ctx context.Context, keys []string) (map[string]productInput, error) {
		if !src.closed || len(keys) > 500 {
			t.Fatalf("closed=%t, keys=%d", src.closed, len(keys))
		}
		requested += len(keys)
		return nil, nil
	}
	run, err := importer.Stage(ctx, identity(), catalogMapper(t), src, target)
	if err != nil {
		t.Fatal(err)
	}
	info, err := run.Info(ctx)
	if err != nil || info.Summary != (importer.Summary{Read: n, New: n - 2, Rejected: 2}) || requested != n-2 {
		t.Fatal(info, requested, err)
	}
	issues, err := run.Errors(ctx, 0, 10)
	if err != nil || len(issues) != 2 || issues[0].Position.Number != 1 || issues[1].Position.Number != int64(n) {
		t.Fatal(issues, err)
	}
	page, err := run.Changes(ctx, 0, n)
	if err != nil || len(page) != 500 {
		t.Fatalf("page size=%d err=%v", len(page), err)
	}
	var cursor int64
	read := 0
	for {
		changes, err := run.Changes(ctx, cursor, 197)
		if err != nil {
			t.Fatal(err)
		}
		if len(changes) == 0 {
			break
		}
		for _, change := range changes {
			read++
			if change.Position.Number != int64(read+1) || change.Key != strconv.Itoa(read+1) {
				t.Fatalf("unexpected change %+v", change)
			}
		}
		cursor = changes[len(changes)-1].Position.Number
	}
	if read != n-2 {
		t.Fatalf("paged %d records, want %d", read, n-2)
	}
}

// BenchmarkStageAndPage measures a complete SQLite-backed preview and report
// traversal with an empty target. Run each size with -benchtime=1x for peak RSS.
func BenchmarkStageAndPage(b *testing.B) {
	for _, size := range []int{10000, 100000, 1000000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			for b.Loop() {
				checkStagedCatalog(b, size)
			}
		})
	}
}
