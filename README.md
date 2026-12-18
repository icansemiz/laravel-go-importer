# Importer for Laravel Go

[![Tests](https://github.com/icansemiz/laravel-go-importer/actions/workflows/tests.yml/badge.svg?branch=main)](https://github.com/icansemiz/laravel-go-importer/actions/workflows/tests.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/icansemiz/laravel-go-importer.svg)](https://pkg.go.dev/github.com/icansemiz/laravel-go-importer)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE.md)
[![Statement coverage on main](https://raw.githubusercontent.com/icansemiz/laravel-go-importer/badges/coverage.svg)](#local-checks)

Importer is an independent community package for
[Laravel for Go](https://github.com/laravel/go). It registers with
[`go.laravel.com`](https://github.com/laravel/go-framework) through
[Laravel's package API](https://laravel.com/go/docs/packages).
Stream a UTF-8 CSV file into a staging table. Prepare one or more typed
reports with different column mappings, defaults, conversions, Laravel
validation rules and optional duplicate keys. The application decides how
to compare results with business data and where to write them.

**v0.1.0** includes a CSV reader.
You can [add a reader](#add-a-reader) for other formats. Staging and reports
use the application's Laravel database connection. See the [tested database
versions](#database-tests) and [release notes](CHANGELOG.md).

[Quick start](#quick-start) · [CSV](#stage-a-csv-file-from-laravel-storage) · [Reports](#prepare-an-independent-report) · [Benchmarks](benchmarks/2026-12-16.md) · [Contributing](CONTRIBUTING.md)

| Task | API |
| --- | --- |
| Store a source without a profile | `importer.Stage(ctx, scope, src)` |
| Page through original records | `run.Rows(ctx, after, limit)` |
| Prepare typed results | `importer.Prepare(ctx, run, mapper)` |
| Flag repeats after conversion | Add `importer.Unique("vendor", "sku")` to `Prepare` |
| Read a saved report | `report.Rows`, `report.Errors`, `report.Duplicates`, `report.Summary` |
| Stream without storing records | `importer.From(ctx).Read` or `mapper.Read` |

## Quick start

Use Go 1.27 or later. Install the latest tagged release from your Laravel Go
application directory.

```sh
go get github.com/icansemiz/laravel-go-importer@v0.1.0
```

The `main` branch and the [standalone reader example](examples/legacyreader)
require `go.laravel.com` v0.4.0. The v0.1.0 tag declares v0.3.0 in
[its go.mod](https://github.com/icansemiz/laravel-go-importer/blob/v0.1.0/go.mod).
If your application uses v0.3.0, review the [Laravel upgrade guide](https://github.com/laravel/go-framework/blob/v0.4.0/docs/upgrade.md#v0-4-0)
before switching to `main`.

### Stage a file

Save this as `importer_test.go` in a new `tests/importer` directory in the
application. This test starts Laravel with SQLite in memory and runs the
package migrations. It reads a CSV row back from the staging table without
creating a products table.

```go
package importer_test

import (
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader/csv"
)

func TestStageCSV(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{importer.New()},
	}, laraveltest.Env(map[string]string{
		"DATABASE_URL": "sqlite::memory:",
	}), laraveltest.RefreshDatabase)
	ctx := client.Context()

	file := strings.NewReader("sku,stock\n0007,3\n")
	src, err := csv.New(ctx, file, csv.Options{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := importer.Stage(ctx, "store-1/acme", src)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := run.Rows(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Fields["sku"].Raw != "0007" {
		t.Fatalf("unexpected rows: %v", rows)
	}
	t.Logf("Staged %d row with SKU %s", len(rows), rows[0].Fields["sku"].Raw)
}
```

Run `go test -v ./tests/importer -run '^TestStageCSV$'`. The log should
contain `Staged 1 row with SKU 0007`. The leading zeros survive staging.

### Register the package in your application

Import `github.com/icansemiz/laravel-go-importer` in `bootstrap/app.go` and
append `importer.New()` to the packages in your existing `laravel.Options`.

```go
Packages: []laravel.Package{importer.New()},
```

Keep your database driver registered and run `laravel migrate` before using
`Stage`. For an example with a file on a Laravel disk, see
[Stage a CSV file from Laravel Storage](#stage-a-csv-file-from-laravel-storage).
To inspect a six-row file with one validation error and a repeated SKU,
see the [catalog fixture](integration/testdata/catalog.csv) and
[report example](#prepare-an-independent-report).

## Configure a record limit

`IMPORTER_MAX_RECORDS` defaults to zero, which allows any number of records.
Negative values fail at startup. To override the environment in Go, register
`importer.New(func(c *importer.Config) { c.MaxRecords = 50_000 })`.

At the limit, the importer reads once more to distinguish a complete source
from an oversized one. It returns `importer.ErrRecordLimit` for an extra record
without delivering it to the callback. Use `errors.Is` to check the error.

## Add a reader

Implement [reader.Reader](reader/reader.go) in your own package and pass it
directly to `Read` or `Stage`. No global registration is required.
The [standalone reader guide](examples/legacyreader/README.md) shows how a
separate Go module handles a supplier feed and uses the same product profile
as an in-memory reader.

- `Next(ctx)` returns one independent record with a one-based position.
  Preserve numbers as text and distinguish missing fields from explicit nulls.
- Return an empty record with `io.EOF` on clean completion. Return any other
  error for a failed read. Respect cancellation before consuming a record.
- `Read` calls `Close` once on every exit. The reader releases resources it
  owns. The application remains responsible for any input it opened.
- A callback error stops the stream. Read and close errors remain available
  through `errors.Is`. Earlier callback side effects cannot be rolled back by
  `Read`, so defer irreversible work until the entire stream succeeds.

Use [readertest.Check](reader/readertest/check.go) with a small expected
fixture to check positions, fields, record stability and clean completion.
It retains the fixture and closes the reader. Use `readertest.New` for test
data, including simulated read and close failures.

## Map and validate a typed input

Define one profile per input type. Only its setters can assign fields. Bind each
source's column names to that profile before preparation. Keep trusted
scope such as the store and supplier in the application.

```go
type ProductInput struct {
	SKU        string `json:"sku"`
	PriceMinor int64  `json:"price_minor"`
	Stock      int64  `json:"stock"`
}

func (p *ProductInput) Rules() validation.Rules {
	return validation.For(p,
		rule.Field(&p.SKU, rule.Required),
		rule.Field(&p.PriceMinor, rule.Min(0)),
		rule.Field(&p.Stock, rule.Min(0)),
	)
}

func productProfile() importer.Profile[ProductInput] {
	return importer.Profile[ProductInput]{
		"sku":         importer.Assign(transform.String(strings.TrimSpace), func(p *ProductInput, s string) { p.SKU = s }),
		"price_minor": importer.Assign(transform.MinorUnits(',', 2), func(p *ProductInput, n int64) { p.PriceMinor = n }),
		"stock":       importer.Assign(transform.Integer, func(p *ProductInput, n int64) { p.Stock = n }),
	}
}
```

The example uses `strings`, `go.laravel.com/validation`,
`go.laravel.com/validation/rule` and the module's `transform` package alongside
the imports above. For this in-memory example, also import
`github.com/icansemiz/laravel-go-importer/reader` and its `readertest` subpackage.
Use the mapper with any `reader.Reader` in a Laravel context.

```go
mapper, err := productProfile().Bind(map[string]string{
    "urun_kodu": "sku", "birim_fiyat": "price_minor", "adet": "stock",
})
if err != nil {
    return err
}
src := readertest.New(reader.Record{Fields: map[string]reader.Value{
    "urun_kodu": {Raw: "0007"}, "birim_fiyat": {Raw: "24,90"}, "adet": {Raw: "0"},
}})
return mapper.Read(ctx, src, func(row importer.Result[ProductInput]) error {
    if len(row.Issues) > 0 {
        // Collect row.Position and row.Issues for the report. Continue reading.
        return nil
    }
    // row.Value contains SKU "0007", PriceMinor 2490 and Stock 0.
    return nil
})
```

The [catalog example](integration/profile_test.go) uses the same profile
with five different sets of source keys. These examples supply records in
memory. File parsing belongs to individual readers.

### Binding and errors

- Map every profile field exactly once. Use the input struct's JSON field names
  as profile keys. Unknown targets, duplicate targets and missing bindings
  fail at bind time. Extra columns remain in the staged source. Mapping ignores them.
- For a missing column, `.Default(reader.Value{Raw: "0"})` on an assignment
  supplies a value before conversion. An explicit null produces `null_field`.
  Empty strings, zero and false reach the converter unchanged.
- Conversion errors and failed Laravel rules produce issues on the record.
  Each issue has a source column, field, code and safe message. Check
  `len(row.Issues)` before using `row.Value`. Rejected records have a zero
  value and raw field contents stay out of issue messages.
- Rules run on fully converted inputs. If a rule cannot run, the stream stops
  and the caller receives the error. To convert one record directly, use
  `mapper.Map(ctx, record)`. Use `mapper.Read` to apply the application's
  record limit and manage the reader's lifetime.

### Built-in conversions

| Converter | Result |
| --- | --- |
| `transform.String(strings.TrimSpace, strings.ToUpper)` | Text with the chosen functions applied in order. Use `strings.ToLower` for lowercase. |
| `transform.Integer` | Signed base-ten `int64` with overflow checks |
| `transform.Boolean` | Boolean from true, false, 1 or 0 |
| `transform.Decimal(',')` | Exact Laravel `numeric.Decimal` with a comma separator for text. Use `'.'` for decimal points. Numeric tokens use a point. |
| `transform.MinorUnits(',', 2)` | Integer minor units. Excess decimal places and overflow reject the row. |
| `transform.Date`, `transform.DateTime` | A YYYY-MM-DD date at midnight UTC or an RFC 3339 timestamp |

A custom converter is a function with signature `func(reader.Value) (V, error)`.
Pair it with a setter accepting the same type `V` in `importer.Assign`. Keep
I/O in the application or in Laravel rules so operational errors can stop the
stream.

## Stage a CSV file from Laravel Storage

Register the package and run `laravel migrate` before staging. Import
`context`, `go.laravel.com/storage` and
`github.com/icansemiz/laravel-go-importer/reader/csv`. Obtain the scope
from the authorized application context. Keep it independent of file contents.

```go
func stageCSV(ctx context.Context, path, scope string) (*importer.Run, error) {
    file, err := storage.ReadStream(ctx, path)
    if err != nil {
        return nil, err
    }
    defer file.Close()

    src, err := csv.New(ctx, file, csv.Options{
        Delimiter: ';',
        MaxBytes: 64 << 20,
        MaxRecordBytes: 64 << 10,
        MaxColumns: 64,
    })
    if err != nil {
        return nil, err
    }
    return importer.Stage(ctx, scope, src)
}
```

`Stage` saves each reader record, including unmapped fields, explicit nulls,
empty strings, type markers and positions. It preserves the reader's view of
the source. CSV quoting and original line endings are handled by the parser.
`run.Info(ctx)` exposes the record count, a SHA-256 digest of the ordered
records including positions, and timestamps. The digest covers parsed data.
Keep the original file if byte-for-byte reproduction is required.

A source becomes visible through the API only after successful reading,
reader closure and publication. A failed stage removes the unpublished run.
Use `run.Rows(ctx, 0, 100)` to inspect the first 100 original records.

### CSV format and limits

- `csv.New` reads the first nonblank record as the header. It accepts UTF-8
  with an optional leading BOM. Names are trimmed and case-sensitive. Blank
  names, duplicates, control characters and missing required names fail before
  staging. `src.Headers()` returns a copy in file order. For optional columns
  with defaults, list only mandatory names in `RequiredHeaders`.
- The default delimiter is a comma. Set `Delimiter` explicitly for other
  formats. Go's `encoding/csv` handles double quotes, doubled quotes, embedded
  delimiters and multiline fields. It normalizes CRLF to LF and skips blank
  lines outside quotes. The reader preserves field whitespace, leading zeros
  and empty strings. All cells are text. The profile handles conversions.
- A header-only file produces zero rows. An empty file, malformed quotes,
  invalid UTF-8, inconsistent field counts or exceeded limits abort
  staging. Use `errors.Is` with the reader's exported errors or the standard
  CSV parser errors. `Position.Number` counts data records from one and
  `Position.Line` identifies each record's first physical line.
- The importer closes the CSV reader. The caller closes the underlying
  stream. When using a network stream, configure a deadline on the source
  to interrupt a blocked read.

| Setting | Default | Scope |
| --- | --- | --- |
| `MaxBytes` | Unlimited | Entire input, including a BOM |
| `MaxRecordBytes` | 1 MiB | Header or one logical record, including line endings and preceding blank lines, excluding the BOM |
| `MaxColumns` | 1,024 | Header width. Each data record must have that width |
| `IMPORTER_MAX_RECORDS` | Unlimited | Data records per import across all readers |

The byte limits apply while parsing. The reader may consume one extra byte
to distinguish an exact limit from an oversized input. Set limits that suit
the application's input sizes and batch size.

## Prepare an independent report

The [working CSV test](integration/csv_test.go) reads this
[six-row catalog](integration/testdata/catalog.csv). After staging, use
the profile defined above to bind any subset of the source columns.

```go
func prepareCatalog(ctx context.Context, run *importer.Run) (*importer.Report[ProductInput], error) {
    mapper, err := productProfile().Bind(map[string]string{
        "urun_kodu": "sku", "birim_fiyat": "price_minor", "adet": "stock",
    })
    if err != nil {
        return nil, err
    }
    return importer.Prepare(ctx, run, mapper, importer.Unique("sku"))
}
```

| Call | Read | Valid | Invalid | Duplicates |
| --- | --- | --- | --- | --- |
| `Prepare(ctx, run, mapper)` | 6 | 5 | 1 | 0 |
| `Prepare(ctx, run, mapper, importer.Unique("sku"))` | 6 | 5 | 1 | 2 |

`report.Summary(ctx)` counts records. One negative stock fails validation.
Both occurrences of `E-05` remain valid and retain their individual prices.
The duplicate count overlaps the valid and invalid counts. The application
decides how to handle these records.

- Omit `Unique` to skip key generation and duplicate detection. Provide
  one key made up of one or more distinct mapped field names. For a profile
  with both fields, `importer.Unique("distributor_code", "sku")` compares the
  entire tuple. Use profile names, even when the file uses different headers.
- All occurrences are flagged across the entire report after conversion,
  including the first. A field with an issue cannot supply a key. An unrelated
  issue can coexist with a duplicate flag. Keys use SHA-256 over an ordered
  JSON tuple. Timestamps compare in UTC and decimal keys ignore trailing
  fractional zeros. The prepared values keep their original scale.
- Prepared fields are flat exported strings, booleans, integers, Laravel
  decimals or times. Use a dedicated input struct with stable JSON tags.
  Only mapped fields are populated. Invalid records carry issues and a zero
  value. Use the same position in the raw run to inspect the original data.
- Every preparation creates a new report ID. A failed rule execution or
  storage error discards that attempt. Previous reports and the source stay
  available until expiry. Preparing again reuses the saved rows without
  opening the input stream.

### Read and reopen

Store the source and report IDs in the application. In another request or
worker, authorize the same scope before calling `OpenRun`. Use the same
input type when reopening a report. A saved report can be read without
running its converters or validation rules again.

```go
func readResults(ctx context.Context, scope, sourceID, reportID string,
    visit func(importer.Result[ProductInput]) error,
) error {
    run, err := importer.OpenRun(ctx, sourceID, scope)
    if err != nil {
        return err
    }
    report, err := importer.OpenReport[ProductInput](ctx, run, reportID)
    if err != nil {
        return err
    }
    var after int64
    for {
        rows, err := report.Rows(ctx, after, 500)
        if err != nil || len(rows) == 0 {
            return err
        }
        for _, row := range rows {
            if err := visit(row); err != nil {
                return err
            }
            after = row.Position.Number
        }
    }
}
```

`Rows`, `Errors` and `Duplicates` take a source record number as their
exclusive cursor and return up to 500 records in source order. Start at zero
and advance with the last result's `Position.Number`. Use `row.Duplicate`
and `row.Issues` independently. Only the application knows how to compare
results with existing data or route them to destination tables.

### Storage, retention and upgrades

`importer_rows` holds the staged source and its prepared rows under separate
IDs. `importer_runs` holds metadata. Each additional report uses additional
storage. All raw columns, including potentially sensitive data, remain in
the database. Limit access and schedule cleanup according to your data policy.

`IMPORTER_RETENTION` defaults to 24h. Configure it through the environment
or `Config.Retention`. The timer starts when the source becomes ready.
Reports share its expiry. Applications receive `importer.ErrRunUnavailable`
for inaccessible or expired records. Run `laravel importer:prune` or call
`importer.Prune(ctx)` from a trusted maintenance task across all scopes.
Cleanup counts each expired source and report separately. Unfinished runs
are skipped. After a process crash, confirm the worker has stopped before
removing abandoned rows through their parent `importer_runs` record.

**Upgrading from a development checkout** — The previous target comparison,
approval and write APIs have been removed. Finish outstanding approvals
using the old version. Run the new migration with `laravel migrate`.
Old previews lack the original source fields and cannot be reopened as staged
sources. Restage from the original files. Expired legacy reports remain
eligible for cleanup.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Missing `importer_runs` or `importer_rows` | Register the package and migrate the same connection the worker uses. |
| Header or field count error | Verify UTF-8, the delimiter and distinct nonblank header names. Quote values containing delimiters. |
| `importer.ErrRunUnavailable` | Check scope, expiry and the original source ID. Reopen reports with the original input type. |
| Unexpected validation failures | Read `report.Errors` and inspect the source record at that position. Check decimal separators, defaults and required fields. |
| Disk usage grows with each preparation | Each report has its own rows. Review retention and schedule `importer:prune`. |

## Local checks

```sh
(
    set -e
    export GOWORK=off
    go mod tidy -diff
    go -C examples/legacyreader mod tidy -diff
    test -z "$(gofmt -l .)"
    go vet ./...
    go -C examples/legacyreader vet ./...
    coverage=$(mktemp -d)
    trap 'rm -r -- "$coverage"' EXIT
    go test -race -count=1 -coverpkg=./... -coverprofile="$coverage/root.out" ./...
    go -C examples/legacyreader test -race -count=1 -coverprofile="$coverage/reader.out" ./...
    awk -f .github/scripts/coverage.awk "$coverage/root.out" "$coverage/reader.out"
)
```

Tests use isolated in-memory and file-backed SQLite databases, including
[preparation in a second process](integration/persistence_test.go). No external
service is required. The example runs separately because `./...` stops at
nested module boundaries. CI requires 100% statement coverage across both
modules. A block executed by multiple test binaries counts once. The README
badge shows the measured result for `main`.

### Database tests

The application chooses its database driver. The server drivers below are
imported by the integration tests only. SQLite runs by default.

| Tested server or library | Laravel driver | Optional test environment variable |
| --- | --- | --- |
| SQLite 3.54.1 | `sqlite.Driver` | None |
| PostgreSQL 16.16 | `postgres.Driver` | `IMPORTER_TEST_POSTGRES_URL` |
| MySQL 8.4.13 | `mysql.Driver` | `IMPORTER_TEST_MYSQL_URL` |
| MariaDB 11.8.6 | `mysql.Driver` | `IMPORTER_TEST_MARIADB_URL` |

For each server you want to test, supply a URL using its `postgres://`,
`mysql://` or `mariadb://` scheme. Use an empty disposable database with a
name such as `importer_test_suite` and an account limited to that database.
The suite checks the name and visible tables before running migrations.
It leaves the schema and synthetic records in place. Provision a fresh
database for each run. Keep these variables unset during regular development.

```sh
go test -race -count=1 -v ./integration -run '^TestImporterDatabases$'
```

The [database suite](integration/databases_test.go) checks migrations,
cleanup after a broken CSV and imports from 1, 4 and 8 concurrent suppliers.
Each supplier sends 1,000 records, including 250 invalid rows. The first
and last share a SKU. The tests verify scope isolation, leading zeros and
an exact monetary value above 2⁵³ in minor units. Inserts use at most
140 records per statement (980 bound values). Large fields may still hit
a server's packet limit.

The [customer example](integration/customers_test.go) stages the columns
`ref,full_name,display_name` once. One report maps `full_name` to `name`.
The other uses `display_name` and flags an empty value. Both reports stay
readable and the original fields remain intact. This example needs only
the importer migrations.

### SQLite benchmarks

See the [full benchmark report](benchmarks/2026-12-16.md) for phase timings,
query counts, resource usage and reproduction instructions.

```sh
go test ./integration -run '^$' -bench '^BenchmarkStageAndPage$' -benchtime=1x
go test ./integration -run '^$' -bench '^BenchmarkCSVPipeline$' -benchtime=1x -count=3 -v
```

The [generated reader benchmark](integration/stream_test.go) uses valid
rows. The [CSV benchmark](integration/benchmark_test.go) generates files of
10,000, 100,000 and 1,000,000 rows with 25% invalid stock values. Every run
starts with a fresh SQLite database. It times file parsing and staging,
report preparation with duplicate detection, and reading every report page.
File generation and migrations are outside the timer.

The CSV benchmark counts Laravel query events and samples Go heap allocations
and SQLite file sizes every 100 queries and at completion. Samples may miss
short peaks. Allow temporary disk space for the CSV, the staged source, the
report and SQLite side files. The benchmarks clean up after a normal run.

In three local runs with the three-column synthetic CSV, one million rows
took a median of 60.57 seconds (54.33–64.18) from staging through reading
the report. The median peak process RSS was 46.27 MiB, and the sampled
SQLite files reached about 611 MiB. This used Go 1.27.0, SQLite 3.54.1,
Linux amd64, an Intel Core i9-13900HX, NVMe storage and `GOMAXPROCS=6`.
Wider records, extra reports, database settings and validation rules can
change these figures substantially.

## Project

See [how to contribute](CONTRIBUTING.md), [security reporting](SECURITY.md)
and the [MIT license](LICENSE.md). OpenAI Codex assisted with development,
tests and documentation.
