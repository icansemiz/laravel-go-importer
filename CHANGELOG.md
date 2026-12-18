# Changelog

## v0.2.0 — 2026-12-18

- Update the importer and the standalone reader example to `go.laravel.com` v0.4.0.
  Existing readers, profiles, staged data and reports stay compatible.
  No new database migration or configuration changes are required.

## v0.1.0 — 2026-12-17

First public release for Go 1.27 and Laravel for Go v0.3.0.

### Added

- Stream UTF-8 CSV files with header checks, configurable delimiters and
  limits on input size, record size, column count and record count.
- Stage reader records once, preserving original fields and positions.
  Reopen a run in its application scope and prepare independent reports.
- Bind columns to typed fields, apply defaults and conversions, and run
  Laravel validation. Page through all results, errors or duplicates.
- Flag every occurrence of an optional key across the report. An unrelated
  validation issue can coexist with a duplicate flag.
- Register migrations and the `importer:prune` command with Laravel.
  Staged data and reports expire together after 24 hours by default.
- Implement custom readers using `reader.Reader` and `readertest.Check`.
  See the [standalone example](examples/legacyreader/README.md).

### Upgrading from a development checkout

The earlier `Target`, `Preview` and `Apply` APIs were removed. Finish pending
approvals with the old code, run `laravel migrate` after updating and stage
the original files again. The application owns comparisons, approvals and
writes to business tables. Duplicate flags leave all records in the report.

### Limits

CSV is the only built-in file format. Prepared fields must be flat scalar
values supported by the [mapper](README.md#prepare-an-independent-report).
Staging retains unmapped columns. Plan storage for the raw run and each report.
See [database tests](README.md#database-tests) for the exact versions exercised.
