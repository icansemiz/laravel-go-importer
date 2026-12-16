# Importer for Laravel Go

A community package for [Laravel for Go](https://github.com/laravel/go).
Stream a [CSV catalog](integration/testdata/catalog.csv) or records from a
custom reader in a request, console command or job.

**Development status** — Read, map and validate records. Preview changes in
memory or save a preview in the Laravel database for approval in a later
request or process. CSV is the first built-in file reader. SQLite is the tested
database. The first release is still in development.

## Try it locally

Use Go 1.27 and `go.laravel.com` v0.3.0. With the application and this checkout
in sibling directories, add both to a local Go workspace. From the application
directory, run `go work init . ../laravel-go-importer` for a new workspace or
`go work use ../laravel-go-importer` for an existing one.

Import `github.com/icansemiz/laravel-go-importer` in `bootstrap/app.go` and add
the package to the application's existing `laravel.Options`.

```go
Packages: []laravel.Package{importer.New()},
```

This small test uses a real Laravel application and a single record held in
memory. The code stays a string, including the leading zeros.

```go
package importer_test

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func TestReadCode(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{importer.New()},
	})
	ctx := client.Context()
	src := readertest.New(reader.Record{
		Fields: map[string]reader.Value{"code": {Raw: "0007"}},
	})

	var code string
	err := importer.From(ctx).Read(ctx, src, func(row reader.Record) error {
		code = row.Fields["code"].Raw
		return nil
	})
	if err != nil || code != "0007" {
		t.Fatalf("code = %q, err = %v", code, err)
	}
}
```

In a handler, pass the request as the context. Commands and jobs can use the
context Laravel provides. See the [SQLite catalog test](integration/catalog_test.go)
for a six-record example that checks that reading leaves the catalog unchanged.

## Configure a record limit

`IMPORTER_MAX_RECORDS` defaults to zero, which allows any number of records.
Negative values fail at startup. To override the environment in Go, register
`importer.New(func(c *importer.Config) { c.MaxRecords = 50_000 })`.

At the limit, the importer reads once more to distinguish a complete source
from an oversized one. It returns `importer.ErrRecordLimit` for an extra record
without delivering it to the callback. Use `errors.Is` to check the error.

## Add a reader

Implement [reader.Reader](reader/reader.go) in your own package and pass it
directly to `Read`, `Preview` or `Stage`. No global registration is required.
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
source's column names to that profile before opening the reader. Keep trusted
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
the imports above. In a function receiving a Laravel context, use the mapper
with any `reader.Reader`.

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
  fail at bind time. Extra columns in a record are ignored.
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

## Stream a CSV file from Laravel Storage

Open a stream with `storage.ReadStream` and pass it to the [CSV reader](reader/csv).
This example uses the product profile above, a trusted identity and the
application's scoped target. Register the package and run `laravel migrate`
before staging. Import `context`, `maps`, `slices`, `go.laravel.com/storage`
and `github.com/icansemiz/laravel-go-importer/reader/csv`.

```go
func stageCSV(ctx context.Context, path string, id importer.Identity,
    target importer.Target[ProductInput, string],
) (*importer.Run[ProductInput, string], error) {
    mapping := map[string]string{
        "urun_kodu": "sku", "birim_fiyat": "price_minor", "adet": "stock",
    }
    mapper, err := productProfile().Bind(mapping)
    if err != nil {
        return nil, err
    }
    file, err := storage.ReadStream(ctx, path)
    if err != nil {
        return nil, err
    }
    defer file.Close()

    src, err := csv.New(ctx, file, csv.Options{
        Delimiter:       ';',
        RequiredHeaders: slices.Sorted(maps.Keys(mapping)),
        MaxBytes:        64 << 20,
        MaxRecordBytes:  64 << 10,
        MaxColumns:      32,
    })
    if err != nil {
        return nil, err
    }
    return importer.Stage(ctx, id, mapper, src, target)
}
```

The [working example](integration/csv_test.go) reads a [six-row catalog](integration/testdata/catalog.csv).
Its first data row begins on line 2. Staging produces one new product, one
update, one unchanged product and three rejected records. Approving the
valid rows writes two products. Importing the same file again writes zero.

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
  invalid UTF-8, inconsistent field counts or exceeded limits abort the
  preview. Use `errors.Is` with the reader's exported errors or the standard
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

## Preview changes before approval

Use `importer.Preview` with a bound mapper and a scoped `Target`. This
keeps the plan in memory for small inputs. Set a record limit
appropriate for your process. A batch size limits target reads and writes,
while the preview retains data proportional to the input.

This example uses the product profile above. The application supplies a
`load` function and a `write` function bound to the same authorized store
and supplier. See the [Laravel SQLite example](integration/preview_test.go)
for both callbacks, transaction handling and conflict checks.

```go
target := importer.Target[ProductInput, string]{
    Key: func(p ProductInput) (string, bool) { return p.SKU, p.SKU != "" },
    Load: load,
    Write: write,
    BatchSize: 500,
}
plan, err := importer.Preview(ctx, mapper, src, target)
if err != nil {
    return err
}
summary := plan.Summary()
changes := plan.Changes(0, 25)
rejected := plan.Errors(0, 25)
```

The preview closes the entire source before looking up target rows. It never
calls `Write`. A read, close, rule execution or lookup failure returns no plan.
For each page, pass the last item's `Position.Number` as the next cursor.
Changes include the scoped key, source position, new-record flag, before and
after values, and sorted names of changed fields. Each rejected record counts
once, even if it has several issues.

The [six-record example](integration/preview_test.go) has the following outcome
after the application explicitly approves the valid rows.

| Preview | Read | New | Changed | Unchanged | Rejected | Writes on approval |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| First pass | 6 | 1 | 1 | 1 | 3 | 2 |
| Same input again | 6 | 0 | 0 | 3 | 3 | 0 |

### Identity and comparison

- Derive the key from converted identity fields. Return false for an unusable
  identity. The key function also sees partial inputs when another field failed
  conversion. All occurrences of a repeated key are rejected, even across batches.
- Use strings, booleans, integers, or arrays and structs of these types as keys.
  A struct key preserves the boundaries of composite identifiers. Match your
  database's uniqueness rules in the application.
- Use flat exported fields named by the profile's JSON keys. Preview supports
  strings, booleans, integers, Laravel decimals and Go times. Decimals compare
  by amount and timestamps by instant. Unmanaged fields are excluded from both
  snapshots. Keys absent from the source never cause deletions.

### Approval and conflicts

1. Show the proposed changes and errors to the authorized user. Keep the plan
   private to the application and its original scope. Omitting `Write` makes it
   read-only.
2. On approval, call `plan.Apply(ctx)`. Rejected records block the entire write
   with `importer.ErrRejectedRows`. Use `plan.ApplyValid(ctx)` only if the user
   explicitly accepts skipping every rejected record.
3. The plan rechecks each batch against its snapshot. The application writer
   must also check the previous values and unique keys **inside its transaction**,
   returning `importer.ErrTargetChanged` on a conflict. Update only managed
   fields. A failed batch must be rolled back by the writer.
4. Inspect `Written`, `Remaining` and the returned error. Earlier committed
   batches survive a later failure. Once a write attempt starts the plan is
   single-use, even across concurrent calls. Build a fresh preview to recover.

## Save a preview in the database

Use `importer.Stage` when approval may happen in a later request or when the
source is too large for an in-memory plan. Register `importer.New()` as above
and run `laravel migrate` in the application. The two [package migrations](migrations)
create `importer_runs` for identity, state and counts, and `importer_rows` for
temporary input and report entries. Use a persistent database shared by the
processes that review and approve runs. Enable foreign key enforcement for
cascading cleanup.

In the first request, authorize the user and create the scoped target as in
the [catalog test](integration/run_test.go). Use a fresh reader for this call.

```go
identity := importer.Identity{
    Scope: "store-1/acme", Target: "catalog", Profile: "products", Version: "v1",
}
run, err := importer.Stage(ctx, identity, mapper, src, target)
if err != nil {
    return "", err
}
return run.ID(), nil
```

On each subsequent request, authorize access again. Rebuild the identity,
mapper and target from trusted application data. The ID alone grants no
access. Bind both callbacks to the same store and supplier used in the scope.
In the example, `present` is the application's review function.

```go
run, err := importer.OpenRun(ctx, id, identity, mapper, target)
if err != nil {
    return err
}
info, err := run.Info(ctx)
if err != nil {
    return err
}
changes, err := run.Changes(ctx, 0, 25)
if err != nil {
    return err
}
rejected, err := run.Errors(ctx, 0, 25)
if err != nil {
    return err
}
return present(info, changes, rejected)
```

- The run becomes `ready` after the source closes successfully and comparison
  finishes. Approval uses the saved values without reopening the source.
  `info.SourceHash` is SHA-256 over an ordered stream of JSON field maps,
  each followed by a newline. File bytes and source locations are excluded.
- Changes to scope, target, profile, version, Go types, field bindings or
  defaults prevent reopening. Bump `Version` when changing validation,
  transformations, normalization, key logic or the meaning of a destination.
  The package cannot identify changes to function bodies. Use deterministic
  JSON representations for input values and keys. Export composite key fields.
- The database index finds duplicate keys across batches. Staging and target
  calls use up to 500 records per batch. Size individual records in the reader.
  Use the last returned `Position.Number` as the next cursor for `Changes`,
  `Errors` and `Committed`. Each page holds at most 500 entries.

### Approve a saved run

After explicit approval, reopen the run and call `run.Apply(ctx)` or, to
accept skipping all rejected rows, `run.ApplyValid(ctx)`. A conditional
database update lets one caller move the run from `ready` to `applying`.
A competing approval receives `importer.ErrPlanUsed`.

Each batch runs in a Laravel `db.Transaction`. Use the supplied context and
the same database connection for both `Load` and conditional `Write`. Avoid
wrapping the entire import in an outer transaction. The target writes and
progress cursor commit together. Keep external effects such as indexing
outside the transaction. Read `run.Committed(ctx, after, limit)` for the
changes that have committed so far.

On success the run is `applied`. A conflict or failed write rolls back that
batch, stops the run and marks it `failed`. Earlier batches remain committed.
`info.Applied.Written` counts them. The next `info.FailedBatch` changes after
`info.LastRecord` belong to the failed group. Subtract that group from
`info.Applied.Remaining` to count changes that were never attempted.
Review the cause and create a fresh preview to recover.

### Retention and cleanup

Set `IMPORTER_RETENTION=24h` (the default) or override `Config.Retention` with
a positive Go duration. The lifetime starts when the preview becomes ready.
Expired or inaccessible runs return `importer.ErrRunUnavailable`.

Schedule `laravel importer:prune` or call `importer.Prune(ctx)` from a trusted
maintenance task. It removes expired ready, applied and failed runs across
all scopes. Reports contain projected before and after values in plain JSON.
Restrict database access, account for storage proportional to the input and
set retention to match your data policy.

The cleanup command skips `reading` and `applying` runs. After a process
crash, flag runs with no activity for a full retention interval for manual
review (`updated_ns` is Unix time in nanoseconds). Confirm that the worker
has stopped and inspect `written` and `last_record`. An administrator can
then remove abandoned staging data by deleting that run with a condition on
its ID, observed state and unchanged `updated_ns`. A fresh preview will
compare against any previously committed writes.

## Local checks

```sh
go mod tidy -diff
test -z "$(gofmt -l .)"
go vet ./...
(
    set -e
    coverage=$(mktemp)
    trap 'rm -f "$coverage"' EXIT
    go test -race -count=1 -coverpkg=./... -coverprofile="$coverage" ./...
    go tool cover -func="$coverage" | tail -1
)
GOWORK=off go -C examples/legacyreader test -race -count=1 -cover ./...
```

Tests use isolated in-memory and file-backed SQLite databases, including
[approval in a second process](integration/persistence_test.go). No external
service is required. Run the example command separately because the root
`./...` pattern stops at nested module boundaries.

To measure staging and report pagination for 10,000, 100,000 and 1,000,000
generated records, run the [SQLite benchmark](integration/stream_test.go).

```sh
go test ./integration -run '^$' -bench '^BenchmarkStageAndPage$' -benchtime=1x
```

It creates a temporary database per run, looks up keys against an empty
in-memory target and checks every change. It excludes file parsing, real
target queries and approval writes. Allow space for both input and report
data, especially when the temporary directory uses a RAM-backed filesystem.
Go removes the benchmark's temporary database when the benchmark finishes
normally. The application maintenance command only manages saved runs in
the configured application database.

Developed with assistance from OpenAI Codex.
