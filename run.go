package importer

import (
	"context"
	"errors"
	"time"

	"go.laravel.com/db"

	"github.com/icansemiz/laravel-go-importer/internal/store"
)

// ErrRunUnavailable covers unknown, expired and out-of-scope previews.
var ErrRunUnavailable = store.ErrUnavailable

// RunInfo is a point-in-time view of a saved preview and its committed progress.
type RunInfo struct {
	// State is ready, applying, applied or failed.
	State      string
	SourceHash string
	Summary    Summary
	Applied    Applied
	// LastRecord is the last committed source position. The next FailedBatch
	// changes belong to the failed group, included in Applied.Remaining.
	LastRecord           int64
	FailedBatch          int
	UpdatedAt, ExpiresAt time.Time
}

// OpenRun reopens a saved preview without reopening the original source.
func OpenRun[T any, K comparable](ctx context.Context, id string, identity Identity, m *Mapper[T], target Target[T, K]) (*Run[T, K], error) {
	run, err := bindRun(ctx, identity, m, target)
	if err != nil {
		return nil, err
	}
	run.id = id
	if _, err := run.lookup(ctx); err != nil {
		return nil, err
	}
	return run, nil
}

func (r *Run[T, K]) lookup(ctx context.Context) (store.Run, error) {
	if r.plan.app != From(ctx) {
		return store.Run{}, ErrRunUnavailable
	}
	return store.Lookup(ctx, r.id, r.binding)
}

// Info returns the current state, source fingerprint and committed counters.
func (r *Run[T, K]) Info(ctx context.Context) (RunInfo, error) {
	meta, err := r.lookup(ctx)
	if err != nil {
		return RunInfo{}, err
	}
	return RunInfo{
		State: meta.State, SourceHash: meta.SourceHash,
		Summary: Summary{
			Read: meta.ReadCount, New: meta.NewCount, Changed: meta.ChangedCount,
			Unchanged: meta.UnchangedCount, Rejected: meta.RejectedCount,
		},
		Applied:    Applied{Written: meta.Written, Remaining: meta.NewCount + meta.ChangedCount - meta.Written},
		LastRecord: meta.LastRecord, FailedBatch: meta.FailedBatch,
		UpdatedAt: time.Unix(0, meta.UpdatedNS).UTC(), ExpiresAt: time.Unix(0, meta.ExpiresNS).UTC(),
	}, nil
}

// Changes returns proposed changes after a source record number, up to 500 per call.
func (r *Run[T, K]) Changes(ctx context.Context, after int64, limit int) ([]Change[T, K], error) {
	meta, err := r.lookup(ctx)
	if err != nil {
		return nil, err
	}
	return store.Page[Change[T, K]](ctx, r.id, store.Change, after, int64(meta.ReadCount), min(maxRunBatch, max(0, limit)))
}

// Errors pages through the rejected records in source order.
func (r *Run[T, K]) Errors(ctx context.Context, after int64, limit int) ([]Rejection, error) {
	meta, err := r.lookup(ctx)
	if err != nil {
		return nil, err
	}
	return store.Page[Rejection](ctx, r.id, store.Rejection, after, int64(meta.ReadCount), min(maxRunBatch, max(0, limit)))
}

// Committed exposes only changes whose destination transaction has committed.
func (r *Run[T, K]) Committed(ctx context.Context, after int64, limit int) ([]Change[T, K], error) {
	meta, err := r.lookup(ctx)
	if err != nil {
		return nil, err
	}
	return store.Page[Change[T, K]](ctx, r.id, store.Change, after, meta.LastRecord, min(maxRunBatch, max(0, limit)))
}

// Apply claims the saved preview if it has no rejected records.
func (r *Run[T, K]) Apply(ctx context.Context) (Applied, error) { return r.apply(ctx, false) }

// ApplyValid explicitly approves skipping every rejected record.
func (r *Run[T, K]) ApplyValid(ctx context.Context) (Applied, error) { return r.apply(ctx, true) }

func (r *Run[T, K]) apply(ctx context.Context, partial bool) (Applied, error) {
	info, err := r.Info(ctx)
	if err != nil {
		return Applied{}, err
	}
	result := info.Applied
	if r.plan.target.Write == nil {
		return result, errors.New("importer: preview has no writer")
	}
	if info.State != store.Ready {
		return result, ErrPlanUsed
	}
	if info.Summary.Rejected > 0 && !partial {
		return result, ErrRejectedRows
	}
	if err := store.Claim(ctx, r.id, r.binding); err != nil {
		if errors.Is(err, store.ErrClaimed) {
			return result, ErrPlanUsed
		}
		return result, err
	}
	var cursor int64
	for {
		next, count, err := r.commit(ctx, cursor, result.Remaining, info.Summary.Read)
		if err != nil {
			return result, errors.Join(err, store.Fail(ctx, r.id, store.Applying, min(result.Remaining, r.plan.target.BatchSize)))
		}
		result.Written += count
		result.Remaining -= count
		if result.Remaining == 0 {
			return result, nil
		}
		cursor = next
	}
}

func (r *Run[T, K]) commit(ctx context.Context, after int64, remaining, total int) (int64, int, error) {
	limit := min(remaining, r.plan.target.BatchSize)
	changes, err := store.Page[Change[T, K]](ctx, r.id, store.Change, after, int64(total), limit)
	if err != nil {
		return after, 0, err
	}
	if len(changes) != limit {
		return after, 0, errors.New("importer: incomplete change report")
	}
	last := after
	for _, change := range changes {
		key, ok := r.plan.target.Key(change.After)
		if !ok || key != change.Key || change.Position.Number <= last || change.Position.Number > int64(total) {
			return after, 0, ErrRunUnavailable
		}
		last = change.Position.Number
	}
	err = db.Transaction(ctx, func(tx context.Context) error {
		if len(changes) > 0 {
			if err := r.plan.writeBatch(tx, changes); err != nil {
				return err
			}
		}
		return store.Advance(tx, r.id, after, last, len(changes), remaining == len(changes))
	})
	return last, len(changes), err
}
