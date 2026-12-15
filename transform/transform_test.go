package transform_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/transform"
)

func TestStringPipeline(t *testing.T) {
	steps := []func(string) string{strings.TrimSpace, strings.ToUpper}
	code := transform.String(steps...)
	steps[1] = strings.ToLower
	if s, err := code(reader.Value{Raw: " 00ab "}); err != nil || s != "00AB" {
		t.Errorf("code %q: %v", s, err)
	}
	if _, err := code(reader.Value{Kind: reader.Null}); err == nil {
		t.Error("converted null to text")
	}
	if transform.String(nil) != nil {
		t.Error("accepted a nil transform")
	}
}

func TestInteger(t *testing.T) {
	if n, err := transform.Integer(reader.Value{Raw: " -0012 "}); err != nil || n != -12 {
		t.Errorf("%d: %v", n, err)
	}
	for _, bad := range []reader.Value{{Raw: "1.2"}, {Raw: "9223372036854775808"}, {Kind: reader.Boolean, Raw: "1"}} {
		if _, err := transform.Integer(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestBoolean(t *testing.T) {
	for raw, want := range map[string]bool{" TRUE ": true, "1": true, "False": false, "0": false} {
		if got, err := transform.Boolean(reader.Value{Raw: raw}); err != nil || got != want {
			t.Errorf("%q: %v, %v", raw, got, err)
		}
	}
	for _, bad := range []reader.Value{{Raw: "unknown"}, {Kind: reader.Null}} {
		if _, err := transform.Boolean(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestDates(t *testing.T) {
	date, err := transform.Date(reader.Value{Raw: "2024-02-29"})
	if err != nil || date != time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC) {
		t.Errorf("date %v: %v", date, err)
	}
	instant, err := transform.DateTime(reader.Value{Raw: "2024-02-29T12:15:00+03:00"})
	if err != nil || !instant.Equal(date.Add(9*time.Hour+15*time.Minute)) {
		t.Errorf("time %v: %v", instant, err)
	}
	if _, err := transform.Date(reader.Value{Raw: "2023-02-29"}); err == nil {
		t.Error("accepted impossible date")
	}
	if _, err := transform.DateTime(reader.Value{Kind: reader.Number, Raw: "0"}); err == nil {
		t.Error("accepted a numeric timestamp")
	}
}

func TestDecimalPrecision(t *testing.T) {
	decimal := transform.Decimal(',')
	d, err := decimal(reader.Value{Raw: " 9007199254740993,0190 "})
	if err != nil || d.String() != "9007199254740993.0190" {
		t.Errorf("decimal %v: %v", d, err)
	}
	for _, bad := range []reader.Value{{Raw: "1.234,56"}, {Raw: "1,2,3"}, {Kind: reader.Boolean}, {Kind: reader.Number, Raw: "1,00"}} {
		if _, err := decimal(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if transform.Decimal(';') != nil || transform.MinorUnits('.', -1) != nil || transform.MinorUnits('.', 19) != nil {
		t.Error("accepted invalid decimal settings")
	}
}

func TestMinorUnits(t *testing.T) {
	cents := transform.MinorUnits(',', 2)
	for raw, want := range map[string]int64{
		"24,90": 2490, "0": 0, "1,5": 150, "-0,01": -1, "92233720368547758,07": math.MaxInt64,
		"-92233720368547758,08": math.MinInt64,
	} {
		if got, err := cents(reader.Value{Raw: raw}); err != nil || got != want {
			t.Errorf("%q: %d, %v", raw, got, err)
		}
	}
	for _, bad := range []string{"1,001", "1,000", "92233720368547758,08", "-92233720368547758,09", "", "10.01"} {
		if _, err := cents(reader.Value{Raw: bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
