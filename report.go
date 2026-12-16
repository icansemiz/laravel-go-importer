package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/icansemiz/laravel-go-importer/internal/store"
)

// Summary counts input records. Duplicates overlap Valid and Invalid.
type Summary struct{ Read, Valid, Invalid, Duplicates int }

// Report is a saved set of prepared rows for one source and input type.
type Report[T any] struct {
	run *Run
	id  string
}

func (r *Report[T]) ID() string { return r.id }

func reportBinding[T any](sourceID string) string {
	t := reflect.TypeFor[T]()
	return digest([]byte("importer/report/v2\n" + sourceID + "\n" + t.PkgPath() + "\n" + t.String()))
}

// OpenReport reopens a report with its original source and input type.
func OpenReport[T any](ctx context.Context, run *Run, id string) (*Report[T], error) {
	report := &Report[T]{run: run, id: id}
	if _, err := report.Summary(ctx); err != nil {
		return nil, err
	}
	return report, nil
}

func (r *Report[T]) Summary(ctx context.Context) (Summary, error) {
	if r == nil || r.run == nil || r.run.app != From(ctx) {
		return Summary{}, ErrRunUnavailable
	}
	meta, err := store.Lookup(ctx, r.id, r.run.scope, reportBinding[T](r.run.id))
	if err != nil {
		return Summary{}, err
	}
	if meta.SourceID != r.run.id {
		return Summary{}, ErrRunUnavailable
	}
	return Summary{
		Read: meta.ReadCount, Valid: meta.ReadCount - meta.RejectedCount,
		Invalid: meta.RejectedCount, Duplicates: meta.DuplicateCount,
	}, nil
}

// Rows includes every result, even if invalid or repeated.
func (r *Report[T]) Rows(ctx context.Context, after int64, limit int) ([]Result[T], error) {
	return r.page(ctx, after, limit, store.All)
}

// Errors returns records with conversion or validation issues.
func (r *Report[T]) Errors(ctx context.Context, after int64, limit int) ([]Result[T], error) {
	return r.page(ctx, after, limit, store.Errors)
}

// Duplicates returns all occurrences, including the first one.
func (r *Report[T]) Duplicates(ctx context.Context, after int64, limit int) ([]Result[T], error) {
	return r.page(ctx, after, limit, store.Duplicates)
}

func (r *Report[T]) page(ctx context.Context, after int64, limit int, filter store.Filter) ([]Result[T], error) {
	summary, err := r.Summary(ctx)
	if err != nil {
		return nil, err
	}
	after = max(after, 0)
	if limit <= 0 || after >= int64(summary.Read) {
		return nil, nil
	}
	size := min(pageSize, limit, summary.Read-int(after))
	rows, err := store.Page(ctx, r.id, store.Result, after, size, filter)
	if err != nil {
		return nil, err
	}
	if filter == store.All && len(rows) != size {
		return nil, ErrRunUnavailable
	}
	out := make([]Result[T], len(rows))
	for i, row := range rows {
		if json.Unmarshal([]byte(row.Payload), &out[i]) != nil || out[i].Position.Number != row.RecordNo || row.RecordNo > int64(summary.Read) {
			return nil, fmt.Errorf("importer: unreadable report record %d", row.RecordNo)
		}
		out[i].Duplicate = row.IsDuplicate != 0
	}
	return out, nil
}
