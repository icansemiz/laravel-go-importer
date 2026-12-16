package importer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"sync/atomic"

	"github.com/icansemiz/laravel-go-importer/internal/reconcile"
	"github.com/icansemiz/laravel-go-importer/reader"
)

// Target describes a single authorized destination. Capture the trusted scope
// in the callbacks. Use a struct key for a composite identity.
type Target[T any, K comparable] struct {
	// Key also sees partially converted rows to detect duplicate identities.
	// Return false when the identity itself is missing or invalid.
	Key func(T) (K, bool)
	// Load reads the requested keys in one batch. Omit keys that do not exist.
	Load func(context.Context, []K) (map[K]T, error)
	// Write must atomically insert new keys and condition updates on Before.
	// Return ErrTargetChanged on a conflict. Leave nil for read-only previews.
	Write func(context.Context, []Change[T, K]) error
	// BatchSize defaults to 500. It bounds calls to Load and Write, not the plan.
	BatchSize int
}

// Summary counts each input record once, regardless of its number of issues.
type Summary struct {
	Read, New, Changed, Unchanged, Rejected int
}

// Change contains only mapped fields. New rows include every managed field in
// Fields. Updates include just the fields whose values changed.
type Change[T any, K comparable] struct {
	Position      reader.Position
	Key           K
	New           bool
	Before, After T
	Fields        []string
}

// Rejection groups all issues for one input record.
type Rejection struct {
	Position reader.Position
	Issues   []Issue
}

// Plan holds an in-memory preview for a single application. Keep it private to
// the authorized caller. Copies share the same single-use approval.
type Plan[T any, K comparable] struct {
	app      *Importer
	target   Target[T, K]
	fields   reconcile.Fields[T]
	summary  Summary
	changes  []Change[T, K]
	rejected []Rejection
	used     *atomic.Bool
}

type candidate[T any, K comparable] struct {
	Position reader.Position
	Key      K
	Keyed    bool
	Value    T
	Issues   []Issue
}

func (p *Plan[T, K]) convert(ctx context.Context, mapper *Mapper[T], row reader.Record) (candidate[T, K], error) {
	var input T
	result, err := mapper.mapInto(ctx, row, &input)
	if err != nil {
		return candidate[T, K]{}, err
	}
	value := p.fields.Project(input)
	key, ok := p.target.Key(value)
	if !ok {
		result.Issues = append(result.Issues, Issue{Code: "invalid_key", Message: "Record has no usable key."})
	}
	return candidate[T, K]{row.Position, key, ok, value, result.Issues}, nil
}

func (p *Plan[T, K]) reject(row candidate[T, K], repeated bool) bool {
	if repeated {
		row.Issues = append(row.Issues, Issue{Code: "duplicate_key", Message: "Key occurs more than once in this source."})
	}
	if len(row.Issues) == 0 {
		return false
	}
	p.rejected = append(p.rejected, Rejection{row.Position, row.Issues})
	p.summary.Rejected++
	return true
}

// Preview consumes and closes src before querying the target. It never writes.
// This in-memory implementation retains records and keys for the entire input.
func Preview[T any, K comparable](ctx context.Context, mapper *Mapper[T], src reader.Reader, target Target[T, K]) (*Plan[T, K], error) {
	im := From(ctx)
	if src == nil {
		return nil, errors.New("importer: missing reader")
	}
	fields, err := target.check(mapper)
	if err != nil {
		return nil, closeReader(src, err)
	}
	if target.BatchSize == 0 {
		target.BatchSize = 500
	}
	plan := &Plan[T, K]{app: im, target: target, fields: fields, used: new(atomic.Bool)}
	var rows []candidate[T, K]
	counts := make(map[K]int)
	err = im.Read(ctx, src, func(row reader.Record) error {
		item, err := plan.convert(ctx, mapper, row)
		if err != nil {
			return err
		}
		if item.Keyed {
			counts[item.Key]++
		}
		rows = append(rows, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	plan.summary.Read = len(rows)
	valid := rows[:0]
	for _, row := range rows {
		if !plan.reject(row, row.Keyed && counts[row.Key] > 1) {
			valid = append(valid, row)
		}
	}
	for batch := range slices.Chunk(valid, target.BatchSize) {
		if err := plan.compare(ctx, batch); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return plan, nil
}

func (t Target[T, K]) check(m *Mapper[T]) (reconcile.Fields[T], error) {
	if m == nil || len(m.fields) == 0 || t.Key == nil || t.Load == nil || t.BatchSize < 0 {
		return reconcile.Fields[T]{}, errors.New("importer: preview requires a bound mapper, Key, Load and a nonnegative batch size")
	}
	if !reconcile.StableKey(reflect.TypeFor[K]()) {
		return reconcile.Fields[T]{}, errors.New("importer: use a value key built from strings, booleans or integers")
	}
	return reconcile.Compile[T](slices.Sorted(maps.Keys(m.sources)))
}

func (p *Plan[T, K]) compare(ctx context.Context, batch []candidate[T, K]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	keys := make([]K, len(batch))
	for i, r := range batch {
		keys[i] = r.Key
	}
	current, err := p.target.Load(ctx, keys)
	if err != nil {
		return fmt.Errorf("importer: load target: %w", err)
	}
	for _, row := range batch {
		before, exists := current[row.Key]
		before = p.fields.Project(before)
		names := p.fields.Changes(before, row.Value, exists)
		switch {
		case !exists:
			p.summary.New++
		case len(names) > 0:
			p.summary.Changed++
		default:
			p.summary.Unchanged++
			continue
		}
		p.changes = append(p.changes, Change[T, K]{
			Position: row.Position, Key: row.Key, New: !exists,
			Before: before, After: row.Value, Fields: names,
		})
	}
	return nil
}

// Summary returns a copy of the input counts.
func (p *Plan[T, K]) Summary() Summary { return p.summary }

// Changes returns inserts and updates after the given record number. Start at
// zero and use the last result's Position.Number to continue.
func (p *Plan[T, K]) Changes(after int64, limit int) []Change[T, K] {
	start := sort.Search(len(p.changes), func(i int) bool { return p.changes[i].Position.Number > after })
	tail := p.changes[start:]
	return copyChanges(tail[:min(len(tail), max(0, limit))])
}

func copyChanges[T any, K comparable](changes []Change[T, K]) []Change[T, K] {
	out := slices.Clone(changes)
	for i := range out {
		out[i].Fields = slices.Clone(out[i].Fields)
	}
	return out
}

// Errors uses the same cursor as Changes and returns one entry per rejected row.
func (p *Plan[T, K]) Errors(after int64, limit int) []Rejection {
	start := sort.Search(len(p.rejected), func(i int) bool { return p.rejected[i].Position.Number > after })
	tail := p.rejected[start:]
	out := slices.Clone(tail[:min(len(tail), max(0, limit))])
	for i := range out {
		out[i].Issues = slices.Clone(out[i].Issues)
	}
	return out
}
