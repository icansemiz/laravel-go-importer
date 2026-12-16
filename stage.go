package importer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode/utf8"

	"go.laravel.com/date"

	"github.com/icansemiz/laravel-go-importer/internal/store"
	"github.com/icansemiz/laravel-go-importer/reader"
)

const maxRunBatch = 500

// Identity binds a saved preview to an authorized application scope, destination
// and profile revision. Bump Version whenever rules, transforms or key logic change.
type Identity struct {
	Scope, Target, Profile, Version string
}

// Run is a handle to an immutable saved preview. Use OpenRun in another request
// or process with the same authorized identity, mapper and destination.
type Run[T any, K comparable] struct {
	id, binding string
	plan        Plan[T, K]
}

// ID returns the opaque identifier. Knowledge of the ID alone is not authorization.
func (r *Run[T, K]) ID() string { return r.id }

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func bindRun[T any, K comparable](ctx context.Context, identity Identity, m *Mapper[T], target Target[T, K]) (*Run[T, K], error) {
	fields, err := target.check(m)
	if err != nil {
		return nil, err
	}
	for _, v := range []string{identity.Scope, identity.Target, identity.Profile, identity.Version} {
		if !utf8.ValidString(v) || strings.TrimSpace(v) == "" || len(v) > 255 {
			return nil, errors.New("importer: scope, target, profile and version must each contain 1 to 255 bytes of UTF-8 text")
		}
	}
	// A closure has no persistent identity. The application version covers its
	// semantics, while this fingerprint detects changed mappings and defaults.
	defaults := make(map[string]reader.Value)
	for _, b := range m.fields {
		if b.field.fallback != nil {
			defaults[b.target] = *b.field.fallback
		}
	}
	input, key := reflect.TypeFor[T](), reflect.TypeFor[K]()
	encoded, _ := json.Marshal([]any{identity, m.sources, defaults, input.PkgPath(), input.String(), key.PkgPath(), key.String()})
	if target.BatchSize == 0 || target.BatchSize > maxRunBatch {
		target.BatchSize = maxRunBatch
	}
	return &Run[T, K]{binding: digest(encoded), plan: Plan[T, K]{app: From(ctx), target: target, fields: fields}}, nil
}

// Stage streams records into the application's database. Only a complete,
// successfully closed source can become a ready preview. No target is written.
func Stage[T any, K comparable](ctx context.Context, identity Identity, m *Mapper[T], src reader.Reader, target Target[T, K]) (*Run[T, K], error) {
	if src == nil {
		return nil, errors.New("importer: missing reader")
	}
	run, err := bindRun(ctx, identity, m, target)
	if err != nil {
		return nil, closeReader(src, err)
	}
	var token [16]byte
	rand.Read(token[:])
	run.id = hex.EncodeToString(token[:])
	meta := store.Run{
		ID: run.id, BindingHash: run.binding, ScopeHash: digest([]byte(identity.Scope)),
		ProfileName: identity.Profile, ProfileVersion: identity.Version, TargetName: identity.Target,
		ExpiresNS: date.Now(ctx).Add(run.plan.app.retention).UnixNano(),
	}
	if err := store.Start(ctx, meta); err != nil {
		return nil, closeReader(src, err)
	}
	if err := run.build(ctx, m, src, meta); err != nil {
		return nil, errors.Join(err, store.Fail(ctx, run.id, store.Reading, 0))
	}
	return run, nil
}

func (r *Run[T, K]) build(ctx context.Context, m *Mapper[T], src reader.Reader, meta store.Run) error {
	hash := sha256.New()

	buf := make([]store.Row, 0, r.plan.target.BatchSize)
	err := r.plan.app.Read(ctx, src, func(row reader.Record) error {
		// JSON orders string map keys and separates each record with a newline.
		data, _ := json.Marshal(row.Fields)
		hash.Write(data)
		hash.Write([]byte{'\n'})
		item, err := r.plan.convert(ctx, m, row)
		if err != nil {
			return err
		}
		staged, err := r.encode(item)
		if err != nil {
			return fmt.Errorf("importer: stage record %d: %w", row.Position.Number, err)
		}
		meta.ReadCount++
		buf = append(buf, staged)
		if len(buf) < cap(buf) {
			return nil
		}
		if err = store.Insert(ctx, r.id, buf); err != nil {
			return err
		}
		clear(buf)
		buf = buf[:0]
		return store.Touch(ctx, r.id)
	})
	if err != nil {
		return err
	}
	if err := store.Insert(ctx, r.id, buf); err != nil {
		return err
	}
	meta.SourceHash = hex.EncodeToString(hash.Sum(nil))
	for after := int64(0); after < int64(meta.ReadCount); {
		rows, err := store.Inputs(ctx, r.id, after, r.plan.target.BatchSize)
		if err != nil {
			return err
		}
		if len(rows) == 0 || rows[len(rows)-1].RecordNo != after+int64(len(rows)) {
			return errors.New("importer: incomplete staging data")
		}
		if err := r.compare(ctx, rows, &meta); err != nil {
			return err
		}
		after = rows[len(rows)-1].RecordNo
	}
	meta.ExpiresNS = date.Now(ctx).Add(r.plan.app.retention).UnixNano()
	return store.Publish(ctx, meta)
}

func (r *Run[T, K]) encode(item candidate[T, K]) (store.Row, error) {
	row := store.Row{RecordNo: item.Position.Number, Kind: store.Input}
	if item.Keyed {
		key, err := json.Marshal(item.Key)
		if err != nil {
			return row, err
		}
		var decoded K
		if json.Unmarshal(key, &decoded) != nil || decoded != item.Key {
			return row, errors.New("identity must round-trip through JSON, including all key components")
		}
		row.KeyHash = digest(key)
	}
	if len(item.Issues) > 0 {
		// Preserve the key fingerprint for duplicate detection, not rejected data.
		item = candidate[T, K]{Position: item.Position, Issues: item.Issues}
	}
	data, err := json.Marshal(item)
	row.Payload = string(data)
	return row, err
}

func (r *Run[T, K]) compare(ctx context.Context, rows []store.Row, meta *store.Run) error {
	// One scratch plan per page reuses the same comparison rules as Preview.
	batch := r.plan
	valid := make([]candidate[T, K], 0, len(rows))
	for _, row := range rows {
		var item candidate[T, K]
		if err := json.Unmarshal([]byte(row.Payload), &item); err != nil {
			return err
		}
		if item.Position.Number != row.RecordNo || (!item.Keyed && len(item.Issues) == 0) {
			return fmt.Errorf("importer: inconsistent input at record %d", row.RecordNo)
		}
		if !batch.reject(item, row.Repeated != 0) {
			valid = append(valid, item)
		}
	}
	if len(valid) > 0 {
		if err := batch.compare(ctx, valid); err != nil {
			return err
		}
	}
	reports := make([]store.Row, 0, len(batch.changes)+len(batch.rejected))
	for _, change := range batch.changes {
		b, err := json.Marshal(change)
		if err != nil {
			return err
		}
		reports = append(reports, store.Row{Kind: store.Change, RecordNo: change.Position.Number, Payload: string(b)})
	}
	for _, rejected := range batch.rejected {
		b, _ := json.Marshal(rejected)
		reports = append(reports, store.Row{Kind: store.Rejection, RecordNo: rejected.Position.Number, Payload: string(b)})
	}
	meta.NewCount += batch.summary.New
	meta.ChangedCount += batch.summary.Changed
	meta.UnchangedCount += batch.summary.Unchanged
	meta.RejectedCount += batch.summary.Rejected
	if err := store.Insert(ctx, r.id, reports); err != nil {
		return err
	}
	return store.Touch(ctx, r.id)
}
