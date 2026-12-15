// Package reconcile compares only explicitly mapped fields of a flat input.
package reconcile

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"go.laravel.com/numeric"
)

type column struct {
	name  string
	index int
}

// Fields resolves the profile's JSON names once, outside the record loop.
type Fields[T any] struct {
	columns []column
}

func Compile[T any](names []string) (Fields[T], error) {
	typ := reflect.TypeFor[T]()
	indexes := make(map[string]int)
	for i := range typ.NumField() {
		f := typ.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if _, exists := indexes[name]; exists {
			return Fields[T]{}, fmt.Errorf("importer: ambiguous input field %q", name)
		}
		indexes[name] = i
	}
	fields := Fields[T]{}
	for _, name := range names {
		i, ok := indexes[name]
		if !ok {
			return Fields[T]{}, fmt.Errorf("importer: no input field for %q", name)
		}
		t := typ.Field(i).Type
		if !scalar(t) && t != reflect.TypeFor[numeric.Decimal]() && t != reflect.TypeFor[time.Time]() {
			return Fields[T]{}, fmt.Errorf("importer: unsupported preview field %q (%s)", name, t)
		}
		fields.columns = append(fields.columns, column{name, i})
	}
	return fields, nil
}

func scalar(t reflect.Type) bool {
	k := t.Kind()
	return k == reflect.String || k == reflect.Bool || (k >= reflect.Int && k <= reflect.Uint64)
}

// StableKey excludes reference identity, non-reflexive floating point keys and
// interface values that might panic when inserted into a map.
func StableKey(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			if !StableKey(t.Field(i).Type) {
				return false
			}
		}
		return true
	case reflect.Array:
		return StableKey(t.Elem())
	default:
		return scalar(t)
	}
}

// Project drops all fields outside the profile, including untracked metadata.
func (f Fields[T]) Project(value T) T {
	var out T
	dest, src := reflect.ValueOf(&out).Elem(), reflect.ValueOf(value)
	for _, c := range f.columns {
		dest.Field(c.index).Set(src.Field(c.index))
	}
	return out
}

// Changes returns managed names in profile order. An insert includes all fields.
func (f Fields[T]) Changes(before, after T, exists bool) []string {
	a, b := reflect.ValueOf(before), reflect.ValueOf(after)
	var names []string
	for _, c := range f.columns {
		if !exists || !equal(a.Field(c.index).Interface(), b.Field(c.index).Interface()) {
			names = append(names, c.name)
		}
	}
	return names
}

func equal(a, b any) bool {
	switch v := a.(type) {
	case numeric.Decimal:
		return v.Equal(b.(numeric.Decimal))
	case time.Time:
		return v.Equal(b.(time.Time))
	default:
		return a == b
	}
}
