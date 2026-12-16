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

type priceKey struct{ SKU, Currency string }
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
	id := importer.Identity{Scope: "shop", Target: "prices", Profile: "schedule", Version: "v1"}
	target := importer.Target[scheduledPrice, priceKey]{
		Key:  func(p scheduledPrice) (priceKey, bool) { return priceKey{p.SKU, p.Currency}, true },
		Load: func(context.Context, []priceKey) (map[priceKey]scheduledPrice, error) { return nil, nil },
	}
	if run, err := importer.Stage(ctx, id, mapper, source("unknown"), target); run != nil || !errors.Is(err, errCurrencyService) {
		t.Fatal(run, err)
	}
	run, err := importer.Stage(ctx, id, mapper, source("TRY"), target)
	if err != nil {
		t.Fatal(err)
	}
	page, err := run.Changes(ctx, 0, 10)
	if err != nil || len(page) != 1 {
		t.Fatal(page, err)
	}
	entry := page[0]
	if entry.Key != (priceKey{"0007", "TRY"}) || entry.After.Amount.String() != "9007199254740993.01" ||
		!entry.After.Starts.Equal(time.Date(2026, 12, 16, 1, 5, 6, 123000000, time.UTC)) {
		t.Fatal(entry)
	}

	target.Load = func(ctx context.Context, keys []priceKey) (map[priceKey]scheduledPrice, error) {
		return map[priceKey]scheduledPrice{keys[0]: {Starts: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}}, nil
	}
	if run, err := importer.Stage(ctx, id, mapper, source("TRY"), target); err == nil || run != nil {
		t.Fatal("unrepresentable value published")
	}
	client.AssertDatabaseCount("importer_runs", 1)
}

type legacyCode string

func (k legacyCode) MarshalText() ([]byte, error) {
	if k == "" {
		return nil, errors.New("empty code")
	}
	return []byte("truncated"), nil
}

func TestKeyMustSurviveStorage(t *testing.T) {
	client, rows := catalog(t)
	for _, key := range []legacyCode{"", "0007"} {
		target := importer.Target[productInput, legacyCode]{
			Key: func(productInput) (legacyCode, bool) { return key, true },
			Load: func(context.Context, []legacyCode) (map[legacyCode]productInput, error) {
				t.Fatal("loaded invalid key")
				return nil, nil
			},
		}
		run, err := importer.Stage(client.Context(), identity(), catalogMapper(t), readertest.New(rows[0]), target)
		if run != nil || err == nil {
			t.Fatal(run, err)
		}
	}
	client.AssertDatabaseCount("importer_runs", 0)
}
