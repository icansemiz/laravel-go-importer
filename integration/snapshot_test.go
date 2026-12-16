package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.laravel.com/numeric"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
	"github.com/icansemiz/laravel-go-importer/transform"
)

type scheduledPrice struct {
	SKU      string          `json:"sku"`
	Currency string          `json:"currency"`
	Amount   numeric.Decimal `json:"amount"`
	Starts   time.Time       `json:"starts"`
}

var errCurrencyService = errors.New("currency service unavailable")

func (p *scheduledPrice) Rules() validation.Rules {
	return validation.For(p, rule.Field(&p.Currency, rule.Func(func(context.Context, validation.Field) error {
		if p.Currency == "unknown" {
			return errCurrencyService
		}
		return nil
	})))
}

func TestPriceSnapshot(t *testing.T) {
	client, _ := catalog(t)
	ctx := client.Context()
	profile := importer.Profile[scheduledPrice]{
		"sku":      importer.Assign(transform.String(), func(p *scheduledPrice, v string) { p.SKU = v }),
		"currency": importer.Assign(transform.String(), func(p *scheduledPrice, v string) { p.Currency = v }),
		"amount":   importer.Assign(transform.Decimal(','), func(p *scheduledPrice, v numeric.Decimal) { p.Amount = v }),
		"starts":   importer.Assign(transform.DateTime, func(p *scheduledPrice, v time.Time) { p.Starts = v }),
	}
	mapper, err := profile.Bind(map[string]string{"code": "sku", "currency": "currency", "price": "amount", "date": "starts"})
	if err != nil {
		t.Fatal(err)
	}
	source := func(currency string) reader.Reader {
		return readertest.New(reader.Record{Fields: map[string]reader.Value{
			"code": {Raw: "0007"}, "currency": {Raw: currency}, "price": {Raw: "9007199254740993,01"}, "date": {Raw: "2026-12-16T04:05:06.123+03:00"},
		}})
	}
	for _, currency := range []string{"unknown", "TRY"} {
		run, err := importer.Stage(ctx, scope, source(currency))
		if err != nil {
			t.Fatal(err)
		}
		report, err := importer.Prepare(ctx, run, mapper, importer.Unique("sku", "currency"))
		if currency == "unknown" {
			if report != nil || !errors.Is(err, errCurrencyService) {
				t.Fatal(report, err)
			}
			if raw, e := run.Rows(ctx, 0, 1); e != nil || len(raw) != 1 {
				t.Fatal(raw, e)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		page, err := report.Rows(ctx, 0, 10)
		if err != nil || len(page) != 1 {
			t.Fatal(page, err)
		}
		value := page[0].Value
		if value.SKU != "0007" || value.Currency != "TRY" || value.Amount.String() != "9007199254740993.01" || !value.Starts.Equal(time.Date(2026, 12, 16, 1, 5, 6, 123000000, time.UTC)) {
			t.Fatal(value)
		}
	}
	client.AssertDatabaseCount("importer_runs", 3)
}

func TestConvertedKeysCompareEqualInstantsAndDecimals(t *testing.T) {
	c, _ := catalog(t)
	ctx := c.Context()
	type price struct {
		At     time.Time
		Amount numeric.Decimal
	}
	profile := importer.Profile[price]{
		"At":     importer.Assign(transform.DateTime, func(p *price, t time.Time) { p.At = t }),
		"Amount": importer.Assign(transform.Decimal(','), func(p *price, v numeric.Decimal) { p.Amount = v }),
	}
	m, err := profile.Bind(map[string]string{"code": "At", "price": "Amount"})
	if err != nil {
		t.Fatal(err)
	}
	const instant = "2026-01-02T03:04:05Z"
	run, err := importer.Stage(ctx, scope, readertest.New(
		product(instant, "12,3", ""), product("2026-01-02T04:04:05+01:00", "12,300", ""),
		product(instant, "120", ""), product(instant, "12", "")))
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, m, importer.Unique("Amount", "At"))
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := report.Duplicates(ctx, 0, 10)
	if err != nil || len(repeated) != 2 || repeated[0].Value.Amount.String() != "12.3" || repeated[1].Value.Amount.String() != "12.300" {
		t.Fatal(repeated, err)
	}
}

func TestUnencodableResultKeepsOriginal(t *testing.T) {
	client, rows := catalog(t)
	ctx := client.Context()
	type dated struct{ At time.Time }
	p := importer.Profile[dated]{"At": importer.Assign(transform.String(), func(d *dated, _ string) { d.At = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) })}
	m, err := p.Bind(map[string]string{"code": "At"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := importer.Stage(ctx, scope, readertest.New(rows[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range [][]importer.PrepareOption{nil, {importer.Unique("At")}} {
		if report, err := importer.Prepare(ctx, run, m, opts...); err == nil || report != nil {
			t.Fatal(report, err)
		}
	}
	client.AssertDatabaseCount("importer_runs", 1)
	client.AssertDatabaseCount("importer_rows", 1)
}
