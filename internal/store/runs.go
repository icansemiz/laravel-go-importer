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
	reading = "reading"
	ready   = "ready"
)

var ErrUnavailable = errors.New("importer: saved import unavailable")

type Run struct {
	ID                                       string `db:"run_id"`
	SourceID                                 string `db:"source_id"`
	ScopeHash, BindingHash, SourceHash       string
	ReadCount, RejectedCount, DuplicateCount int
	UpdatedNS                                int64 `db:"updated_ns"`
	ExpiresNS                                int64 `db:"expires_ns"`
}

func Start(ctx context.Context, r Run, kind string) error {
	// Earlier migrations require target_name even for a source without a destination.
	return db.Table("importer_runs").Insert(ctx, db.Values{
		"run_id": r.ID, "source_id": r.SourceID, "scope_hash": r.ScopeHash, "binding_hash": r.BindingHash,
		"profile_name": kind, "profile_version": "2", "target_name": "", "state": reading,
		"updated_ns": date.Now(ctx).UnixNano(), "expires_ns": r.ExpiresNS,
	})
}

func touch(ctx context.Context, id string) error {
	_, err := db.Exec(ctx, "update importer_runs set updated_ns=? where run_id=? and state=?", date.Now(ctx).UnixNano(), id, reading)
	return err
}

func Lookup(ctx context.Context, id, scope, binding string) (Run, error) {
	runs, err := db.Select[Run](ctx, `select run_id,source_id,scope_hash,binding_hash,source_hash,
        read_count,rejected_count,duplicate_count,updated_ns,expires_ns
        from importer_runs where run_id=? and scope_hash=? and binding_hash=? and state=?`, id, scope, binding, ready)
	if err != nil {
		return Run{}, err
	}
	if len(runs) != 1 || runs[0].ID != id || runs[0].ScopeHash != scope || runs[0].BindingHash != binding || runs[0].ExpiresNS <= date.Now(ctx).UnixNano() {
		return Run{}, ErrUnavailable
	}
	return runs[0], nil
}

func affected(result sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func Publish(ctx context.Context, r Run, kind string) error {
	now := date.Now(ctx).UnixNano()
	if r.ExpiresNS <= now {
		return ErrUnavailable
	}
	n, err := affected(db.Exec(ctx, `update importer_runs set state=?, source_hash=?,read_count=?,
        rejected_count=?,duplicate_count=?,updated_ns=?,expires_ns=?
        where run_id=? and state=? and (select count(*) from importer_rows where run_id=? and kind=?)=?`,
		ready, r.SourceHash, r.ReadCount, r.RejectedCount, r.DuplicateCount, now, r.ExpiresNS,
		r.ID, reading, r.ID, kind, r.ReadCount))
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrUnavailable
	}
	return nil
}

// Discard removes only the unpublished attempt, even after cancellation.
func Discard(ctx context.Context, id string) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, err := db.Exec(cleanup, "delete from importer_runs where run_id=? and state=?", id, reading)
	return err
}

// Prune rechecks state at deletion time so it cannot remove an active run.
// The foreign key removes staged records and reports in the same statement.
func Prune(ctx context.Context) (int, error) {
	now := date.Now(ctx).UnixNano()
	count := 0
	for {
		ids, err := db.Select[string](ctx, `select run_id from importer_runs where expires_ns<=?
            and state in (?,?,?) order by expires_ns,run_id limit 50`, now, ready, "applied", "failed")
		if err != nil {
			return count, err
		}
		if len(ids) == 0 {
			return count, nil
		}
		n, err := affected(db.Exec(ctx, `delete from importer_runs where run_id in (?) and expires_ns<=? and state in (?,?,?)`,
			db.In(ids), now, ready, "applied", "failed"))
		if err != nil {
			return count, err
		}
		count += int(n)
	}
}
