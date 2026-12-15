// Package readertest provides small fixtures and contract checks for readers.
package readertest

import (
	"context"
	"io"
	"maps"
	"slices"

	"github.com/icansemiz/laravel-go-importer/reader"
)

// Reader replays a finite fixture. Set Err or CloseErr to simulate failures.
type Reader struct {
	records    []reader.Record
	Err        error // Returned after the last record instead of io.EOF.
	CloseErr   error // Returned by Close.
	CloseCalls int   // Number of times the consumer called Close.
}

// New snapshots the records and assigns sequential position numbers.
// Physical lines and paths are preserved.
func New(records ...reader.Record) *Reader {
	rows := slices.Clone(records)
	for i := range rows {
		rows[i].Position.Number = int64(i + 1)
		rows[i].Fields = maps.Clone(rows[i].Fields)
	}
	return &Reader{records: rows}
}

// Next returns the next record without consuming one on cancellation.
func (r *Reader) Next(ctx context.Context) (reader.Record, error) {
	if r.CloseCalls > 0 {
		return reader.Record{}, io.ErrClosedPipe
	}
	if err := ctx.Err(); err != nil {
		return reader.Record{}, err
	}
	if len(r.records) == 0 {
		if r.Err != nil {
			return reader.Record{}, r.Err
		}
		return reader.Record{}, io.EOF
	}
	row := r.records[0]
	r.records = r.records[1:]
	return row, nil
}

// Close records the call and releases any remaining records.
func (r *Reader) Close() error {
	r.CloseCalls++
	r.records = nil
	return r.CloseErr
}
