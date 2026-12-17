# Write a reader in your own Go module

This example adapts a supplier feed for [Importer for Laravel Go](../../README.md).
The [reader](reader.go) uses the Go standard library and the public
`github.com/icansemiz/laravel-go-importer/reader` package. The application in
[catalog_test.go](catalog_test.go) supplies Laravel Go, SQLite and the product rules.

## Run the example

From the repository root with Go 1.27, run

```sh
GOWORK=off go -C examples/legacyreader test -race -count=1 -cover ./...
```

The example has its own [go.mod](go.mod). Its local `replace` points to the
checkout so the example tests changes in the working tree. Run
`bash scripts/check-consumer.sh` from the repository root to test a copy
against an archive of the current commit without the replacement.

After the first tag is available, copy this directory into a separate project.
From that copy, switch to the tagged module and rerun the tests.

```sh
export GOWORK=off
go mod edit -dropreplace=github.com/icansemiz/laravel-go-importer
go mod edit -require=github.com/icansemiz/laravel-go-importer@v0.1.0
go mod tidy
go test ./...
```

## Implement the contract

The feed contains one UTF-8 record per line, with three pipe-separated fields
and no header, quoting or escaping. Both LF and CRLF work. An empty field
is present with an empty value. A blank line is malformed.

```text
0007|24,90|3
A-01|139,50|8
```

1. Accept an `io.Reader`. Let the application manage the lifetime of the input.
   The example uses `bufio.Scanner` with its standard line size limit.
2. In `Next(ctx)`, check cancellation before reading. Return one independent
   `reader.Record` with a one-based `Position.Number`. Set `Position.Line` when
   known. Preserve `0007` and `24,90` as text so the profile can interpret them.
3. Return an empty record with `io.EOF` only at a clean end. Propagate I/O
   errors. Report malformed lines by number without exposing the original data.
4. Implement `Close()` to release resources the reader owns. The importer calls
   it once on success, failure or cancellation. For blocking network reads,
   configure deadlines on the underlying stream.

## Use the same profile

Choose the reader and bind its field names in the application. This snippet
uses the product profile and scope from the catalog test.

```go
mapper, err := productProfile().Bind(map[string]string{
    "kod": "sku", "fiyat": "price_minor", "stok": "stock",
})
if err != nil {
    return err
}
src := legacyreader.New(input)
run, err := importer.Stage(ctx, "store-1/acme", src)
if err != nil {
    return err
}
report, err := importer.Prepare(ctx, run, mapper, importer.Unique("sku"))
if err != nil {
    return err
}
return showReport(run.ID(), report.ID())
```

Here `showReport` is the application's review step. No format registration
is required. Use a fresh reader for each attempt.

Run [readertest.Check](../../reader/readertest/check.go) on a small fixture
and [test malformed input and cancellation](reader_test.go) separately.
The catalog test compares converted results and errors with an in-memory
reader. Five of six records are valid. Both occurrences of the repeated SKU
are flagged and retained. The negative stock produces one issue. A malformed
line aborts staging and leaves no partial source.
