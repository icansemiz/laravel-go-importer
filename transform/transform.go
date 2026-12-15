// Package transform converts individual source values into typed profile inputs.
package transform

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/icansemiz/laravel-go-importer/reader"
)

// Converter parses one field. An error rejects the record. The mapper never
// includes the converter's error text in the record's public issues.
type Converter[V any] func(reader.Value) (V, error)

var errInvalid = errors.New("transform: invalid value")

// String preserves the raw representation and applies the supplied functions
// in order, for example String(strings.TrimSpace, strings.ToUpper).
func String(steps ...func(string) string) Converter[string] {
	steps = slices.Clone(steps)
	for _, step := range steps {
		if step == nil {
			return nil
		}
	}
	return func(v reader.Value) (string, error) {
		if v.Kind != reader.Text && v.Kind != reader.Number && v.Kind != reader.Boolean {
			return "", errInvalid
		}
		s := v.Raw
		for _, step := range steps {
			s = step(s)
		}
		return s, nil
	}
}

// Integer accepts base-ten signed integers including zero.
func Integer(v reader.Value) (int64, error) {
	if v.Kind != reader.Text && v.Kind != reader.Number {
		return 0, errInvalid
	}
	n, err := strconv.ParseInt(strings.TrimSpace(v.Raw), 10, 64)
	if err != nil {
		return 0, errInvalid
	}
	return n, nil
}

// Boolean accepts true, false, 1 and 0, ignoring case and surrounding spaces.
func Boolean(v reader.Value) (bool, error) {
	if v.Kind != reader.Text && v.Kind != reader.Number && v.Kind != reader.Boolean {
		return false, errInvalid
	}
	switch strings.ToLower(strings.TrimSpace(v.Raw)) {
	case "true", "1":
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, errInvalid
	}
}

// Date parses a calendar date (YYYY-MM-DD) at midnight UTC.
func Date(v reader.Value) (time.Time, error) {
	return parseTime(v, time.DateOnly)
}

// DateTime parses an RFC 3339 timestamp with an explicit time zone.
func DateTime(v reader.Value) (time.Time, error) {
	return parseTime(v, time.RFC3339)
}

func parseTime(v reader.Value, layout string) (time.Time, error) {
	if v.Kind != reader.Text {
		return time.Time{}, errInvalid
	}
	value, err := time.Parse(layout, strings.TrimSpace(v.Raw))
	if err != nil {
		return time.Time{}, errInvalid
	}
	return value, nil
}
