package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

const (
	Reading  = "reading"
	Ready    = "ready"
	Applying = "applying"
	Applied  = "applied"
	Failed   = "failed"
)

var (
	ErrUnavailable = errors.New("importer: saved preview unavailable")
	ErrClaimed     = errors.New("importer: saved preview already claimed")
)

type Run struct {
	ID                                      string `db:"run_id"`
	ScopeHash, BindingHash, SourceHash      string
	ProfileName, ProfileVersion, TargetName string
	State                                   string
	ReadCount, NewCount, ChangedCount       int
	UnchangedCount, RejectedCount           int
	Written, FailedBatch                    int
	LastRecord                              int64
	UpdatedNS                               int64 `db:"updated_ns"`
	ExpiresNS                               int64 `db:"expires_ns"`
}

// Touch records progress while a preview is still being built.
func Touch(ctx context.Context, id string) error {
	_, err := db.Exec(ctx, "update importer_runs set updated_ns=? where run_id=? and state=?", date.Now(ctx).UnixNano(), id, Reading)
	return err
}

func Start(ctx context.Context, r Run) error {
	return db.Table("importer_runs").Insert(ctx, db.Values{
		"run_id": r.ID, "scope_hash": r.ScopeHash, "binding_hash": r.BindingHash,
		"profile_name": r.ProfileName, "profile_version": r.ProfileVersion, "target_name": r.TargetName,
		"state": Reading, "updated_ns": date.Now(ctx).UnixNano(), "expires_ns": r.ExpiresNS,
	})
}

func Lookup(ctx context.Context, id, binding string) (Run, error) {
	runs, err := db.Select[Run](ctx, `select * from importer_runs where run_id=? and binding_hash=? and state<>?`, id, binding, Reading)
	if err != nil {
		return Run{}, err
	}
	if len(runs) == 0 || runs[0].ID != id || runs[0].BindingHash != binding || runs[0].ExpiresNS <= date.Now(ctx).UnixNano() {
		return Run{}, ErrUnavailable
	}
	return runs[0], nil
}

func Publish(ctx context.Context, r Run) error {
	return db.Transaction(ctx, func(tx context.Context) error {
		if _, err := db.Exec(tx, "delete from importer_rows where run_id=? and kind=?", r.ID, Input); err != nil {
			return err
		}
		return updateOne(tx, ErrUnavailable, `update importer_runs set state=?, source_hash=?, read_count=?, new_count=?,
            changed_count=?, unchanged_count=?, rejected_count=?, updated_ns=?, expires_ns=?
            where run_id=? and state=?`, Ready, r.SourceHash, r.ReadCount, r.NewCount, r.ChangedCount, r.UnchangedCount, r.RejectedCount,
			date.Now(tx).UnixNano(), r.ExpiresNS, r.ID, Reading)
	})
}

func Claim(ctx context.Context, id, binding string) error {
	now := date.Now(ctx).UnixNano()
	return updateOne(ctx, ErrClaimed, `update importer_runs set state=?,updated_ns=?
        where run_id=? and binding_hash=? and state=? and expires_ns>?`, Applying, now, id, binding, Ready, now)
}

// Advance must use the transaction that wrote the destination. The cursor is
// the last source position in a committed batch, not a row count.
func Advance(ctx context.Context, id string, previous, last int64, count int, complete bool) error {
	state := Applying
	if complete {
		state = Applied
	}
	return updateOne(ctx, ErrClaimed, `update importer_runs set written=written+?,last_record=?,updated_ns=?,state=?
        where run_id=? and state=? and last_record=?`, count, last, date.Now(ctx).UnixNano(), state, id, Applying, previous)
}

func affected(result sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func updateOne(ctx context.Context, missing error, statement string, args ...any) error {
	n, err := affected(db.Exec(ctx, statement, args...))
	if err != nil {
		return err
	}
	if n != 1 {
		return missing
	}
	return nil
}

// Fail preserves committed evidence for interrupted writes and removes partial
// source data from unsuccessful previews. Never reuse a canceled context here.
func Fail(ctx context.Context, id, state string, failedBatch int) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if state == Reading {
		_, err := db.Exec(cleanup, "delete from importer_runs where run_id=? and state=?", id, Reading)
		return err
	}
	_, err := db.Exec(cleanup, "update importer_runs set state=?,updated_ns=?,failed_batch=? where run_id=? and state=?", Failed, date.Now(cleanup).UnixNano(), failedBatch, id, Applying)
	return err
}

// Prune rechecks state at deletion time so it cannot remove an active run.
// The foreign key removes staged records and reports in the same statement.
func Prune(ctx context.Context) (int, error) {
	now := date.Now(ctx).UnixNano()
	count := 0
	for {
		ids, err := db.Select[string](ctx, `select run_id from importer_runs where expires_ns<=?
            and state in (?,?,?) order by expires_ns,run_id limit 50`, now, Ready, Applied, Failed)
		if err != nil {
			return count, err
		}
		if len(ids) == 0 {
			return count, nil
		}
		n, err := affected(db.Exec(ctx, `delete from importer_runs where run_id in (?) and expires_ns<=? and state in (?,?,?)`,
			db.In(ids), now, Ready, Applied, Failed))
		if err != nil {
			return count, err
		}
		count += int(n)
	}
}
