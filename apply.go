package importer

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

var (
	// ErrRejectedRows leaves the plan open for an explicit ApplyValid call.
	ErrRejectedRows = errors.New("importer: rejected records require explicit approval")
	// ErrPlanUsed means an application attempt already started.
	ErrPlanUsed = errors.New("importer: preview already claimed")
	// ErrTargetChanged means the destination no longer matches the preview.
	ErrTargetChanged = errors.New("importer: target changed since preview")
)

// Applied counts only proposed inserts and updates. Remaining includes the
// entire failed batch when a conditional write fails.
type Applied struct {
	Written, Remaining int
}

// Apply writes the approved changes only if the preview has no rejected rows.
func (p *Plan[T, K]) Apply(ctx context.Context) (Applied, error) {
	return p.apply(ctx, false)
}

// ApplyValid explicitly accepts a partial import, excluding all rejected rows.
func (p *Plan[T, K]) ApplyValid(ctx context.Context) (Applied, error) {
	return p.apply(ctx, true)
}

func (p *Plan[T, K]) apply(ctx context.Context, allowRejected bool) (Applied, error) {
	result := Applied{Remaining: len(p.changes)}
	if p.app == nil || From(ctx) != p.app {
		return result, errors.New("importer: preview belongs to a different application")
	}
	if p.target.Write == nil {
		return result, errors.New("importer: preview has no writer")
	}
	if !allowRejected && p.summary.Rejected > 0 {
		return result, ErrRejectedRows
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if !p.used.CompareAndSwap(false, true) {
		return result, ErrPlanUsed
	}
	for batch := range slices.Chunk(p.changes, p.target.BatchSize) {
		if err := p.writeBatch(ctx, batch); err != nil {
			return result, err
		}
		result.Written += len(batch)
		result.Remaining -= len(batch)
	}
	return result, nil
}

func (p *Plan[T, K]) writeBatch(ctx context.Context, batch []Change[T, K]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	keys := make([]K, len(batch))
	for i, change := range batch {
		keys[i] = change.Key
	}
	current, err := p.target.Load(ctx, keys)
	if err != nil {
		return fmt.Errorf("importer: recheck target: %w", err)
	}
	for _, change := range batch {
		value, exists := current[change.Key]
		if exists == change.New || (exists && len(p.fields.Changes(change.Before, value, true)) != 0) {
			return fmt.Errorf("importer: record %d: %w", change.Position.Number, ErrTargetChanged)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Only the writer can close the race between the recheck and commit.
	if err := p.target.Write(ctx, copyChanges(batch)); err != nil {
		return fmt.Errorf("importer: write batch starting at record %d: %w", batch[0].Position.Number, err)
	}
	return nil
}
