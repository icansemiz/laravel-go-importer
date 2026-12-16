// Package store manages staged records and reports on the Laravel connection.
package store

import (
	"context"
	"slices"

	"go.laravel.com/db"
)

const (
	Raw    = "raw"
	Result = "result"
)

type Row struct {
	RecordNo    int64
	Payload     string
	KeyHash     string
	HasErrors   int
	IsDuplicate int
}

// Insert keeps seven parameters per row below SQLite's historical 999 limit.
func Insert(ctx context.Context, id, kind string, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	return db.Transaction(ctx, func(tx context.Context) error {
		for chunk := range slices.Chunk(rows, 140) {
			values := make([]db.Values, len(chunk))
			for i, row := range chunk {
				values[i] = db.Values{
					"run_id": id, "record_no": row.RecordNo, "kind": kind,
					"payload": row.Payload, "key_hash": row.KeyHash,
					"has_errors": row.HasErrors, "is_duplicate": 0,
				}
			}
			if err := db.Table("importer_rows").Insert(tx, values...); err != nil {
				return err
			}
		}
		return touch(tx, id)
	})
}

// MarkDuplicates groups only this report's complete keys, across all pages.
func MarkDuplicates(ctx context.Context, id string) (int, error) {
	n, err := affected(db.Exec(ctx, `update importer_rows set is_duplicate=1
        where run_id=? and kind=? and key_hash in (
            select repeated.key_hash from (
                select key_hash from importer_rows
                where run_id=? and kind=? and key_hash<>''
                group by key_hash having count(*)>1
            ) repeated
        )`, id, Result, id, Result))
	return int(n), err
}

type Filter int

const (
	All Filter = iota
	Errors
	Duplicates
)

func Page(ctx context.Context, id, kind string, after int64, limit int, filter Filter) ([]Row, error) {
	query := `select record_no,payload,is_duplicate from importer_rows where run_id=? and kind=? and record_no>?`
	switch filter {
	case Errors:
		query += " and has_errors=1"
	case Duplicates:
		query += " and is_duplicate=1"
	}
	return db.Select[Row](ctx, query+" order by record_no limit ?", id, kind, after, limit)
}
