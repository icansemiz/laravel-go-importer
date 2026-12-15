package importer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/validation"

	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/transform"
)

// Profile lists the allowed fields of a dedicated input struct. Use the same
// field names as its JSON tags so Laravel failures map back to source fields.
type Profile[T any] map[string]Field[T]

// Field converts and assigns one explicitly allowed input field.
type Field[T any] struct {
	assign   func(*T, reader.Value) error
	fallback *reader.Value
}

// Assign pairs a converter with a typed setter. Setters should only modify dst.
func Assign[T, V any](convert transform.Converter[V], set func(dst *T, value V)) Field[T] {
	if convert == nil || set == nil {
		return Field[T]{}
	}
	return Field[T]{assign: func(dst *T, raw reader.Value) error {
		value, err := convert(raw)
		if err != nil {
			return err
		}
		set(dst, value)
		return nil
	}}
}

// Default supplies input only when the source key is absent. Nulls, empty
// strings, false and zero remain explicit values.
func (f Field[T]) Default(value reader.Value) Field[T] {
	f.fallback = &value
	return f
}

// Mapper is a snapshot of a profile and one source-to-target mapping.
type Mapper[T any] struct {
	fields  []binding[T]
	sources map[string]string
}

type binding[T any] struct {
	source, target string
	field          Field[T]
}

// Bind checks a source-to-target mapping before opening a reader. Every profile
// field must have exactly one binding. Unmapped input columns are ignored.
func (p Profile[T]) Bind(mapping map[string]string) (*Mapper[T], error) {
	if reflect.TypeFor[T]().Kind() != reflect.Struct {
		return nil, errors.New("importer: a profile requires a struct input")
	}
	if len(p) == 0 {
		return nil, errors.New("importer: empty profile")
	}
	sources := make(map[string]string, len(p))
	for _, source := range slices.Sorted(maps.Keys(mapping)) {
		target := mapping[source]
		if strings.TrimSpace(source) == "" || strings.TrimSpace(target) == "" {
			return nil, errors.New("importer: blank mapping name")
		}
		if _, ok := p[target]; !ok {
			return nil, fmt.Errorf("importer: unknown target %q", target)
		}
		if _, ok := sources[target]; ok {
			return nil, fmt.Errorf("importer: multiple sources for %q", target)
		}
		sources[target] = source
	}
	fields := make([]binding[T], 0, len(p))
	for _, name := range slices.Sorted(maps.Keys(p)) {
		field := p[name]
		if field.assign == nil {
			return nil, fmt.Errorf("importer: incomplete field %q", name)
		}
		source, ok := sources[name]
		if !ok {
			return nil, fmt.Errorf("importer: missing mapping for %q", name)
		}
		fields = append(fields, binding[T]{source: source, target: name, field: field})
	}
	return &Mapper[T]{fields: fields, sources: sources}, nil
}

// Result is one mapped record. Value is the zero value of T when Issues is nonempty.
type Result[T any] struct {
	Position reader.Position
	Value    T
	Issues   []Issue
}

// Issue identifies the source column and profile field without exposing raw data.
type Issue struct {
	Source  string
	Field   string
	Code    string
	Message string
}

// Read maps records using the importer registered in the Laravel application.
// An invalid record reaches visit with issues. Reader, validator execution and
// visitor errors abort the stream. The importer always closes the reader.
func (m *Mapper[T]) Read(ctx context.Context, src reader.Reader, visit func(Result[T]) error) error {
	im := From(ctx)
	if visit == nil {
		return im.Read(ctx, src, nil)
	}
	return im.Read(ctx, src, func(row reader.Record) error {
		result, err := m.Map(ctx, row)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return visit(result)
	})
}

// Map converts one record and runs Laravel validation on the complete input.
// Check Issues before using Value. A non-nil error means the rules could not run.
func (m *Mapper[T]) Map(ctx context.Context, row reader.Record) (Result[T], error) {
	return m.mapInto(ctx, row, new(T))
}

// Preview needs the converted key even when an unrelated field fails. Keep
// partially populated inputs private and never return them as successful rows.
func (m *Mapper[T]) mapInto(ctx context.Context, row reader.Record, input *T) (Result[T], error) {
	result := Result[T]{Position: row.Position}
	if m == nil || len(m.fields) == 0 {
		return result, errors.New("importer: bind a profile before mapping")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	for _, b := range m.fields {
		value, ok := row.Fields[b.source]
		if !ok && b.field.fallback != nil {
			value, ok = *b.field.fallback, true
		}
		switch {
		case !ok:
			result.Issues = append(result.Issues, Issue{b.source, b.target, "missing_field", "Source field is missing."})
		case value.Kind == reader.Null:
			result.Issues = append(result.Issues, Issue{b.source, b.target, "null_field", "Source field is null."})
		case b.field.assign(input, value) != nil:
			result.Issues = append(result.Issues, Issue{b.source, b.target, "invalid_" + b.target, "Value could not be converted."})
		}
	}
	if len(result.Issues) > 0 {
		return result, nil
	}
	failed, err := validation.Validate(ctx, input)
	if err != nil {
		return result, fmt.Errorf("importer: validate record %d: %w", row.Position.Number, err)
	}
	for _, failure := range failed {
		field, _, _ := strings.Cut(failure.Field, ".")
		result.Issues = append(result.Issues, Issue{
			Source: m.sources[field], Field: failure.Field, Code: "invalid_" + field, Message: "Value failed validation.",
		})
	}
	if len(result.Issues) == 0 {
		result.Value = *input
	}
	return result, nil
}
