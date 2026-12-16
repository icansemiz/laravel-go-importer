package integration_test

import (
	"bufio"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/migrations"
	"github.com/icansemiz/laravel-go-importer/reader/csv"
)

// Every fourth record fails validation. The first and last share a SKU.
func writeCatalog(b *testing.B, n int) string {
	b.Helper()
	path := filepath.Join(b.TempDir(), "catalog.csv")
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	hash := sha256.New()
	w := bufio.NewWriter(io.MultiWriter(f, hash))
	fmt.Fprintln(w, "urun_kodu;birim_fiyat;adet")
	for i := 1; i <= n; i++ {
		sku, stock := i, "02"
		if i == n {
			sku = 1
		}
		if i%4 == 0 {
			stock = "-1"
		}
		fmt.Fprintf(w, "%08d;24,90;%s\n", sku, stock)
	}

	if err := w.Flush(); err != nil {
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	b.Logf("rows=%d sha256=%x", n, hash.Sum(nil))
	return path
}

type csvMetrics struct {
	stage, prepare, page time.Duration
	queries, heap, disk  uint64
}

func (m *csvMetrics) sample(b *testing.B, path string) {
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	m.heap = max(m.heap, stats.HeapAlloc)
	var size uint64
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		info, err := os.Stat(path + suffix)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			b.Fatal(err)
		}
		size += uint64(info.Size())
	}
	m.disk = max(m.disk, size)
}

func BenchmarkCSVPipeline(b *testing.B) {
	for _, n := range []int{10000, 100000, 1000000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			path := writeCatalog(b, n)
			mapper := csvMapper(b)
			var metrics csvMetrics
			for b.Loop() {
				b.StopTimer()
				metrics.measure(b, n, path, mapper)
				b.StartTimer()
			}
			b.ReportMetric(metrics.stage.Seconds()/float64(b.N), "stage-s/op")
			b.ReportMetric(metrics.prepare.Seconds()/float64(b.N), "prepare-s/op")
			b.ReportMetric(metrics.page.Seconds()/float64(b.N), "page-s/op")
			b.ReportMetric(float64(metrics.queries)/float64(b.N), "queries/op")
			b.ReportMetric(float64(metrics.heap)/(1<<20), "sampled-heap-MiB")
			b.ReportMetric(float64(metrics.disk)/(1<<20), "sampled-db-MiB")
		})
	}
}

func (m *csvMetrics) measure(b *testing.B, n int, path string, mapper *importer.Mapper[productInput]) {
	b.Helper()
	dir := b.TempDir()
	defer os.RemoveAll(dir)
	database := filepath.Join(dir, "catalog.sqlite")
	var queries uint64
	app := databaseApp(b, "sqlite:"+database, sqlite.Driver, func(_ context.Context, _ db.ExecutedQuery) {
		queries++
		if queries%100 == 0 {
			m.sample(b, database)
		}
	})
	defer app.Close()
	ctx := app.Context(b.Context())
	migrator := db.Migrator{DB: db.From(ctx), Migrations: migrations.All}
	if _, err := migrator.Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()

	queries = 0
	b.StartTimer()
	start := time.Now()
	src, err := csv.New(ctx, f, csv.Options{Delimiter: ';'})
	if err != nil {
		b.Fatal(err)
	}
	run, err := importer.Stage(ctx, scope, src)
	if err != nil {
		b.Fatal(err)
	}
	staged := time.Now()
	report, err := importer.Prepare(ctx, run, mapper, importer.Unique("sku"))
	if err != nil {
		b.Fatal(err)
	}
	prepared := time.Now()
	checkCSVReport(b, ctx, report, n)
	m.page += time.Since(prepared)
	m.prepare += prepared.Sub(staged)
	m.stage += staged.Sub(start)
	b.StopTimer()
	m.queries += queries
	m.sample(b, database)
}

func checkCSVReport(b *testing.B, ctx context.Context, report *importer.Report[productInput], n int) {
	b.Helper()
	summary, err := report.Summary(ctx)
	if err != nil || summary != (importer.Summary{Read: n, Valid: n * 3 / 4, Invalid: n / 4, Duplicates: 2}) {
		b.Fatal(summary, err)
	}
	for after := 0; after < n; {
		rows, err := report.Rows(ctx, int64(after), 500)
		if err != nil || len(rows) == 0 {
			b.Fatal(after, err)
		}
		for _, row := range rows {
			after++
			if row.Position.Number != int64(after) || (len(row.Issues) > 0) != (after%4 == 0) || row.Duplicate != (after == 1 || after == n) {
				b.Fatal(after, row)
			}
		}
	}
}
