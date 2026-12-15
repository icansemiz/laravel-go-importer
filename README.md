# Importer for Laravel Go

A community package for [Laravel for Go](https://github.com/laravel/go).
Read records from a custom source in a request, console command or job using
one application-scoped importer.

**Development status** — The Laravel service, reader contract, typed mapping,
conversions and Laravel validation are available locally. Built-in file readers,
change previews and database writes are planned. This package has no published release.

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
directly to `Read`. No global registration is required.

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

## Local checks

```sh
go mod tidy -diff
test -z "$(gofmt -l .)"
go vet ./...
go test -race -count=1 -cover ./...
```

The tests use an isolated in-memory SQLite database. No external service is
required.

Developed with assistance from OpenAI Codex.
