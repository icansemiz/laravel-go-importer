# Contributing to Importer for Laravel Go

## Start locally

Use Go 1.27 and the Laravel Go version pinned in [go.mod](go.mod). Run
commands from the repository root with `GOWORK=off`. SQLite runs in the
test process. No external service is required for the default tests.

```sh
export GOWORK=off
go mod download
go mod verify
go test ./...
go -C examples/legacyreader test ./...
```

Use a small synthetic example to report an issue. Include the Go, importer,
framework and database versions and the smallest input that reproduces the
problem. Keep credentials, business data, real exports and database dumps
out of issues, logs and fixtures. Follow [SECURITY.md](SECURITY.md) for a
potential vulnerability.

## Try a local checkout

For sibling application and package checkouts, run
`go work init . ../laravel-go-importer` in the application directory, or
`go work use . ../laravel-go-importer` in an existing workspace. Keep
the application import path unchanged. Use `GOWORK=off` when testing the
package independently.

## Choose where the change belongs

- **Readers** implement [reader.Reader](reader/reader.go). Keep format parsing,
  limits and physical positions here. Preserve text, missing fields, explicit
  nulls and numeric precision. Use [readertest.Check](reader/readertest/check.go)
  for a small success case. Also test malformed input, cancellation, input
  ownership and close failures. Run the [external reader](examples/legacyreader/README.md)
  to check the contract from another Go module.
- **Profiles** bind source names to explicitly allowed fields. Keep conversions
  independent of the file format. Test missing values, defaults, overflow,
  zero and blank values. For new rules, check the source column and issue code.
  See the [product](integration/profile_test.go) and [customer](integration/customers_test.go)
  tests.
- **Storage** keeps all raw fields in a shared table. A failed stage must not
  leave a published source. A failed preparation must leave the source and
  earlier reports readable. Test scope isolation and rows across page boundaries.
  Add forward migrations and an upgrade test for schema changes. The host
  application owns destination writes.

## Before opening a pull request

1. Add a regression test for the behavior you change. Use `gofmt` on changed
   Go files and run the [local checks](README.md#local-checks). Run the
   [opt-in database tests](README.md#database-tests) when changing SQL.
2. Run `bash scripts/check-consumer.sh` after committing. It packages the
   current commit locally, runs the README test in a fresh module and tests
   a copy of the external reader without its checkout replacement. It needs
   Bash, Git, zip and the dependency cache populated by the local checks.
3. Update the README and [CHANGELOG.md](CHANGELOG.md) for user-visible
   changes. Add an Unreleased section above the latest version if needed.
   Describe compatibility with existing readers, profiles, saved data and
   reports. Document migration and recovery steps for breaking changes.
4. Keep each commit focused. Use an English imperative subject of at most
   72 characters in the form `type(scope): summary`, for example
   `fix(csv): preserve empty trailing fields`. Mark breaking changes with
   `!` and explain them in the commit body.

For a proposed format, describe a real use case with invented data and explain
how the reader streams records and bounds memory. Discuss API changes before
adding a new public dependency.

## Commit messages

To enable the [commit subject check](.githooks/commit-msg) for this checkout,
run `git config --local core.hooksPath .githooks`. It accepts `feat`, `fix`,
`perf`, `refactor`, `test`, `docs`, `build`, `ci`, `chore`, `style` and
`revert`. Use a lowercase scope such as `csv`, `profile` or `storage` and
omit the trailing period. Git-generated merge, revert and autosquash
subjects are exempt.
