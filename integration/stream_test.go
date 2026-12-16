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
	run, err := importer.Stage(ctx, scope, src)
	if err != nil || !src.closed {
		t.Fatal(err, src.closed)
	}
	report, err := importer.Prepare(ctx, run, catalogMapper(t), importer.Unique("sku"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := report.Summary(ctx)
	if err != nil || info != (importer.Summary{Read: n, Valid: n, Duplicates: 2}) {
		t.Fatal(info, err)
	}
	repeated, err := report.Duplicates(ctx, 0, 10)
	if err != nil || len(repeated) != 2 || repeated[0].Position.Number != 1 || repeated[1].Position.Number != int64(n) {
		t.Fatal(repeated, err)
	}
	var after int64
	for {
		rows, err := report.Rows(ctx, after, 1000)
		if err != nil || len(rows) > 500 {
			t.Fatal(len(rows), err)
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			after++
			sku := strconv.FormatInt(after, 10)
			if int(after) == n {
				sku = "1"
			}
			if row.Position.Number != after || row.Value.SKU != sku || row.Duplicate != (after == 1 || int(after) == n) {
				t.Fatal(after, row)
			}
		}
	}
	if int(after) != n {
		t.Fatal(after)
	}
}

// BenchmarkStageAndPage stages, prepares and reads all rows from SQLite.
func BenchmarkStageAndPage(b *testing.B) {
	for _, size := range []int{10000, 100000, 1000000} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			for b.Loop() {
				checkStagedCatalog(b, size)
			}
		})
	}
}
