// Package store manages staged records and approval state on the Laravel connection.
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"go.laravel.com/db"
)

const (
	Input     = "input"
	Change    = "change"
	Rejection = "rejection"
)

// Row encodes a single projected input or report entry.
type Row struct {
	RecordNo int64
	KeyHash  string
	Kind     string
	Payload  string
	Repeated int
}

// Insert keeps five parameters per row below SQLite's historical 999 limit.
func Insert(ctx context.Context, id string, rows []Row) error {
	for chunk := range slices.Chunk(rows, 150) {
		values := make([]db.Values, len(chunk))
		for i, row := range chunk {
			values[i] = db.Values{"run_id": id, "record_no": row.RecordNo, "kind": row.Kind, "key_hash": row.KeyHash, "payload": row.Payload}
		}
		if err := db.Table("importer_rows").Insert(ctx, values...); err != nil {
			return err
		}
	}
	return nil
}

// Inputs checks the complete input via an indexed existence probe. It does not
// build a Go map of every identity, including when a key repeats many times.
func Inputs(ctx context.Context, id string, after int64, limit int) ([]Row, error) {
	return db.Select[Row](ctx, `select r.record_no, r.payload,
        case when r.key_hash <> '' and exists (
            select 1 from importer_rows other
            where other.run_id=r.run_id and other.kind=r.kind
            and other.key_hash=r.key_hash and other.record_no<>r.record_no
        ) then 1 else 0 end as repeated
        from importer_rows r where r.run_id=? and r.kind=? and r.record_no>?
        order by r.record_no limit ?`, id, Input, after, limit)
}

// Page reads the requested range by source record number.
func Page[T any](ctx context.Context, id, kind string, after, through int64, limit int) ([]T, error) {
	rows, err := db.Select[Row](ctx, `select record_no,payload from importer_rows
        where run_id=? and kind=? and record_no>? and record_no<=?
        order by record_no limit ?`, id, kind, after, through, limit)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row.Payload), &out[i]); err != nil {
			return nil, fmt.Errorf("importer: unreadable report at record %d: %w", row.RecordNo, err)
		}
	}
	return out, nil
}
