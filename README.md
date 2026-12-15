# Importer for Laravel Go

A community package for [Laravel for Go](https://github.com/laravel/go).
Read records from a custom source in a request, console command or job using
one application-scoped importer.

**Development status** — The Laravel service, reader contract and test helpers
are available locally. Built-in file readers, field mapping, validation, change
previews and database writes are planned. This package has no published release.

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
