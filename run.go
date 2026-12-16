package importer

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/icansemiz/laravel-go-importer/internal/store"
	"github.com/icansemiz/laravel-go-importer/reader"
)

// ErrRunUnavailable covers unknown, expired and out-of-scope imports and reports.
var ErrRunUnavailable = store.ErrUnavailable

var rawBinding = digest([]byte("importer/raw/v2"))

// Run identifies an immutable staged source.
type Run struct {
	app       *Importer
	id, scope string
}

func (r *Run) ID() string { return r.id }

// RunInfo describes the complete source before any mapping.
type RunInfo struct {
	Read                 int
	SourceHash           string
	UpdatedAt, ExpiresAt time.Time
}

// OpenRun reopens a staged source in an authorized application scope.
func OpenRun(ctx context.Context, id, scope string) (*Run, error) {
	hash, err := scopeHash(scope)
	if err != nil {
		return nil, err
	}
	run := &Run{app: From(ctx), id: id, scope: hash}
	if _, err := run.lookup(ctx); err != nil {
		return nil, err
	}
	return run, nil
}

func (r *Run) lookup(ctx context.Context) (store.Run, error) {
	if r == nil || r.app != From(ctx) {
		return store.Run{}, ErrRunUnavailable
	}
	return store.Lookup(ctx, r.id, r.scope, rawBinding)
}

func (r *Run) Info(ctx context.Context) (RunInfo, error) {
	meta, err := r.lookup(ctx)
	if err != nil {
		return RunInfo{}, err
	}
	return RunInfo{
		Read: meta.ReadCount, SourceHash: meta.SourceHash,
		UpdatedAt: time.Unix(0, meta.UpdatedNS).UTC(), ExpiresAt: time.Unix(0, meta.ExpiresNS).UTC(),
	}, nil
}

// Rows returns up to 500 original records, starting after the given record number.
func (r *Run) Rows(ctx context.Context, after int64, limit int) ([]reader.Record, error) {
	meta, err := r.lookup(ctx)
	if err != nil {
		return nil, err
	}
	return r.rawPage(ctx, meta.ReadCount, after, limit)
}

func (r *Run) rawPage(ctx context.Context, total int, after int64, limit int) ([]reader.Record, error) {
	after = max(0, after)
	if after >= int64(total) || limit <= 0 {
		return nil, nil
	}
	size := min(limit, pageSize, total-int(after))
	rows, err := store.Page(ctx, r.id, store.Raw, after, size, store.All)
	if err != nil {
		return nil, err
	}
	if len(rows) != size {
		return nil, ErrRunUnavailable
	}
	records := make([]reader.Record, len(rows))
	for i, row := range rows {
		number := after + int64(i) + 1
		if row.RecordNo != number || json.Unmarshal([]byte(row.Payload), &records[i]) != nil || records[i].Position.Number != number {
			return nil, fmt.Errorf("importer: unreadable source record %d", number)
		}
	}
	return records, nil
}
