package integration_test

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/migrations"
	csvreader "github.com/icansemiz/laravel-go-importer/reader/csv"
)

func TestImporterDatabases(t *testing.T) {
	for _, test := range []struct {
		scheme string
		driver db.Driver
	}{
		{"sqlite", sqlite.Driver},
		{"postgres", postgres.Driver},
		{"mysql", mysql.Driver},
		{"mariadb", mysql.Driver},
	} {
		t.Run(test.scheme, func(t *testing.T) {
			dsn := "sqlite:" + filepath.Join(t.TempDir(), "imports.sqlite")
			if test.scheme != "sqlite" {
				key := "IMPORTER_TEST_" + strings.ToUpper(test.scheme) + "_URL"
				dsn = os.Getenv(key)
				if dsn == "" {
					t.Skipf("set %s to use an empty test database", key)
				}
				if !testDatabaseURL(dsn, test.scheme) {
					t.Fatalf("%s must point to a dedicated importer_test_* database", key)
				}
			}
			app := databaseApp(t, dsn, test.driver, nil)
			defer app.Close()
			ctx := app.Context(t.Context())
			if test.scheme != "sqlite" {
				checkEmptyDatabase(t, ctx, dsn)
			}
			versionQuery := "select version()"
			if test.scheme == "sqlite" {
				versionQuery = "select sqlite_version()"
			}
			version, err := db.SelectOne[string](ctx, versionQuery)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(version)
			migrator := db.Migrator{DB: db.From(ctx), Migrations: migrations.All}
			for _, want := range []int{len(migrations.All), 0} {
				if n, err := migrator.Migrate(ctx); err != nil || n != want {
					t.Fatalf("migrations = %d, want %d: %v", n, want, err)
				}
			}
			t.Run("interrupted", func(t *testing.T) { checkInterruptedCSV(t, ctx) })
			t.Run("customers", func(t *testing.T) { checkCustomers(t, ctx) })
			for _, suppliers := range []int{1, 4, 8} {
				t.Run(strconv.Itoa(suppliers), func(t *testing.T) {
					mapper := csvMapper(t)
					errs := make([]error, suppliers)
					var workers sync.WaitGroup
					start := make(chan struct{})
					for i := range suppliers {
						workers.Go(func() {
							<-start
							errs[i] = importSupplier(ctx, mapper, i)
						})
					}
					close(start)
					workers.Wait()
					for i, err := range errs {
						if err != nil {
							t.Errorf("supplier %d: %v", i, err)
						}
					}
				})
			}
		})
	}
}

var testName = regexp.MustCompile("^/importer_test_[a-z0-9_]+$")

func testDatabaseURL(dsn, scheme string) bool {
	u, err := url.Parse(dsn)
	return err == nil && u.Scheme == scheme && u.Hostname() != "" && testName.MatchString(u.Path)
}

func TestDatabaseURLGuard(t *testing.T) {
	for _, dsn := range []string{"postgres://localhost/shop", "postgres://localhost/importer_test_", "postgres://localhost/importer_test_db/extra", "mysql://localhost/importer_test_db", "postgres:///importer_test_db", "%"} {
		if testDatabaseURL(dsn, "postgres") {
			t.Errorf("accepted %q", dsn)
		}
	}
	if !testDatabaseURL("postgres://localhost/importer_test_suite?sslmode=disable", "postgres") {
		t.Fatal("valid test database rejected")
	}
}

func checkEmptyDatabase(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	u, _ := url.Parse(dsn)
	nameQuery := "select database()"
	tablesQuery := "select count(*) from information_schema.tables where table_schema=database()"
	if u.Scheme == "postgres" {
		nameQuery = "select current_database()"
		tablesQuery = "select count(*) from information_schema.tables where table_schema not in ('pg_catalog','information_schema')"
	}
	name, err := db.SelectOne[string](ctx, nameQuery)
	if err != nil {
		t.Fatal(err)
	}
	if "/"+name != u.Path {
		t.Fatal("connected database differs from test URL")
	}
	tables, err := db.SelectOne[int](ctx, tablesQuery)
	if err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Fatal("refusing to migrate a non-empty database")
	}
}

func checkInterruptedCSV(t *testing.T, ctx context.Context) {
	data := "code\n" + strings.Repeat("0007\n", 501) + "\"unfinished"
	src, err := csvreader.New(ctx, strings.NewReader(data), csvreader.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if run, err := importer.Stage(ctx, scope, src); run != nil || !errors.Is(err, csv.ErrQuote) {
		t.Fatal(run, err)
	}
	for _, table := range []string{"importer_rows", "importer_runs"} {
		if n, err := db.Table(table).Count(ctx); err != nil || n != 0 {
			t.Fatal(table, n, err)
		}
	}
}

func importSupplier(ctx context.Context, mapper *importer.Mapper[productInput], supplier int) error {
	const n = 1000
	scope := fmt.Sprintf("store-%d/supplier-%d", supplier%2, supplier)
	var data strings.Builder
	data.WriteString("urun_kodu;birim_fiyat;adet\n")
	for i := 1; i <= n; i++ {
		sku, stock := i, supplier+1
		if i == n {
			sku = 1
		}
		if i%4 == 0 {
			stock = -1
		}
		fmt.Fprintf(&data, "%04d;90071992547409,93;%d\n", sku, stock)
	}
	src, err := csvreader.New(ctx, strings.NewReader(data.String()), csvreader.Options{Delimiter: ';'})
	if err != nil {
		return err
	}
	run, err := importer.Stage(ctx, scope, src)
	if err != nil {
		return err
	}
	if _, err := importer.OpenRun(ctx, run.ID(), scope+"/other"); !errors.Is(err, importer.ErrRunUnavailable) {
		return fmt.Errorf("scope check: %v", err)
	}
	report, err := importer.Prepare(ctx, run, mapper, importer.Unique("sku"))
	if err != nil {
		return err
	}
	info, err := report.Summary(ctx)
	if err != nil || info != (importer.Summary{Read: n, Valid: 750, Invalid: 250, Duplicates: 2}) {
		return fmt.Errorf("summary %+v: %v", info, err)
	}
	duplicates, err := report.Duplicates(ctx, 0, 10)
	if err != nil || len(duplicates) != 2 || duplicates[0].Position.Number != 1 || duplicates[1].Position.Number != n {
		return fmt.Errorf("duplicates: %d rows, %v", len(duplicates), err)
	}
	invalid, err := report.Errors(ctx, 0, 500)
	if err != nil || len(invalid) != 250 {
		return fmt.Errorf("errors: %d rows, %v", len(invalid), err)
	}
	for after := 0; after < n; {
		rows, err := report.Rows(ctx, int64(after), 500)
		if err != nil || len(rows) == 0 {
			return fmt.Errorf("after %d: %v", after, err)
		}
		for _, row := range rows {
			after++
			if row.Position.Number != int64(after) || row.Duplicate != (after == 1 || after == n) || (len(row.Issues) > 0) != (after%4 == 0) {
				return fmt.Errorf("wrong status at record %d", after)
			}
			if after%4 != 0 && row.Value != (productInput{SKU: fmt.Sprintf("%04d", after), PriceMinor: 9007199254740993, Stock: int64(supplier + 1)}) {
				return fmt.Errorf("wrong values at record %d", after)
			}
		}
	}
	return nil
}
