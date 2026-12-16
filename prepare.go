package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"go.laravel.com/numeric"

	"github.com/icansemiz/laravel-go-importer/internal/store"
	"github.com/icansemiz/laravel-go-importer/reader"
)

// PrepareOption configures one preparation of a staged source.
type PrepareOption struct{ unique []string }

// Unique flags every occurrence of a repeated tuple of converted profile fields.
// Without this option Prepare skips key generation and duplicate detection.
func Unique(fields ...string) PrepareOption { return PrepareOption{unique: slices.Clone(fields)} }

// Prepare saves a separate immutable report. The caller can reuse run with a
// different mapper. A failure leaves the raw source and prior reports intact.
func Prepare[T any](ctx context.Context, run *Run, mapper *Mapper[T], options ...PrepareOption) (*Report[T], error) {
	source, err := run.lookup(ctx)
	if err != nil {
		return nil, err
	}
	layout, err := compileLayout(mapper, options)
	if err != nil {
		return nil, err
	}
	meta := store.Run{
		ID: newID(), SourceID: run.id, ScopeHash: run.scope, BindingHash: reportBinding[T](run.id),
		SourceHash: source.SourceHash, ReadCount: source.ReadCount, ExpiresNS: source.ExpiresNS,
	}
	if err := store.Start(ctx, meta, store.Result); err != nil {
		return nil, err
	}
	if err := prepareRows(ctx, run, mapper, layout, &meta); err != nil {
		return nil, errors.Join(err, store.Discard(ctx, meta.ID))
	}
	return &Report[T]{run: run, id: meta.ID}, nil
}

func prepareRows[T any](ctx context.Context, run *Run, mapper *Mapper[T], layout fieldLayout, meta *store.Run) error {
	for after := 0; after < meta.ReadCount; {
		records, err := run.rawPage(ctx, meta.ReadCount, int64(after), pageSize)
		if err != nil {
			return err
		}
		rows := make([]store.Row, len(records))
		for i, record := range records {
			row, err := prepareRecord(ctx, mapper, layout, record)
			if err != nil {
				return fmt.Errorf("importer: prepare record %d: %w", record.Position.Number, err)
			}
			rows[i] = row
			meta.RejectedCount += row.HasErrors
		}
		if err := store.Insert(ctx, meta.ID, store.Result, rows); err != nil {
			return err
		}
		after += len(records)
	}
	if len(layout.keys) > 0 {
		n, err := store.MarkDuplicates(ctx, meta.ID)
		if err != nil {
			return err
		}
		meta.DuplicateCount = n
	}
	return store.Publish(ctx, *meta, store.Result)
}

func prepareRecord[T any](ctx context.Context, m *Mapper[T], layout fieldLayout, record reader.Record) (store.Row, error) {
	var input T
	result, err := m.mapInto(ctx, record, &input)
	if err != nil {
		return store.Row{}, err
	}
	row := store.Row{RecordNo: record.Position.Number}
	value := reflect.ValueOf(input)
	if len(result.Issues) > 0 {
		row.HasErrors = 1
	} else {
		var projected T
		dst := reflect.ValueOf(&projected).Elem()
		for _, i := range layout.fields {
			dst.Field(i).Set(value.Field(i))
		}
		result.Value = projected
	}
	if len(layout.keys) > 0 {
		row.KeyHash, err = layout.key(value, result.Issues)
		if err != nil {
			return store.Row{}, err
		}
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return store.Row{}, err
	}
	row.Payload = string(payload)
	return row, nil
}

type fieldLayout struct {
	fields []int
	keys   []keyField
}

type keyField struct {
	name  string
	index int
}

func compileLayout[T any](m *Mapper[T], options []PrepareOption) (fieldLayout, error) {
	var layout fieldLayout
	if m == nil || len(m.fields) == 0 {
		return layout, errors.New("importer: bind a profile before preparing")
	}
	typ := reflect.TypeFor[T]()
	indexes := map[string]int{}
	for i := range typ.NumField() {
		f := typ.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if _, ok := indexes[name]; ok {
			return layout, fmt.Errorf("importer: ambiguous input field %q", name)
		}
		indexes[name] = i
	}
	for _, b := range m.fields {
		i, ok := indexes[b.target]
		if !ok {
			return layout, fmt.Errorf("importer: no input field for %q", b.target)
		}
		t := typ.Field(i).Type
		k := t.Kind()
		scalar := k == reflect.String || k == reflect.Bool || (k >= reflect.Int && k <= reflect.Uint64)
		if !scalar && t != reflect.TypeFor[numeric.Decimal]() && t != reflect.TypeFor[time.Time]() {
			return layout, fmt.Errorf("importer: unsupported prepared field %q (%s)", b.target, t)
		}
		layout.fields = append(layout.fields, i)
	}
	if len(options) == 0 {
		return layout, nil
	}
	if len(options) != 1 || len(options[0].unique) == 0 {
		return layout, errors.New("importer: provide one nonempty Unique key")
	}
	for i, name := range options[0].unique {
		if _, ok := m.sources[name]; !ok || slices.Contains(options[0].unique[:i], name) {
			return layout, fmt.Errorf("importer: invalid unique field %q", name)
		}
		layout.keys = append(layout.keys, keyField{name, indexes[name]})
	}
	return layout, nil
}

func (l fieldLayout) key(v reflect.Value, issues []Issue) (string, error) {
	values := make([]any, len(l.keys))
	for i, k := range l.keys {
		for _, issue := range issues {
			if issue.Field == k.name {
				return "", nil
			}
		}
		values[i] = v.Field(k.index).Interface()
		switch value := values[i].(type) {
		case time.Time:
			values[i] = value.UTC()
		case numeric.Decimal:
			// Equivalent numeric values may have different input scales.
			text := value.String()
			if strings.Contains(text, ".") {
				text = strings.TrimSuffix(strings.TrimRight(text, "0"), ".")
			}
			values[i] = text
		}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return digest(data), nil
}
