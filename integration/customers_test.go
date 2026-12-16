package integration_test

import (
	"context"
	"strings"
	"testing"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader/csv"
	"github.com/icansemiz/laravel-go-importer/transform"
)

type customerInput struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func (c *customerInput) Rules() validation.Rules {
	return validation.For(c, rule.Field(&c.Code, rule.Required), rule.Field(&c.Name, rule.Required))
}

// Only the importer tables exist. Both mappings use the same staged CSV.
func checkCustomers(t *testing.T, ctx context.Context) {
	const data = "ref,full_name,display_name\n0007,Deniz Yılmaz, Deniz 🌊 \n0008,Ada Güneş, \n"
	src, err := csv.New(ctx, strings.NewReader(data), csv.Options{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := importer.Stage(ctx, scope, src)
	if err != nil {
		t.Fatal(err)
	}
	profile := importer.Profile[customerInput]{
		"code": importer.Assign(transform.String(), func(c *customerInput, s string) { c.Code = s }),
		"name": importer.Assign(transform.String(strings.TrimSpace), func(c *customerInput, s string) { c.Name = s }),
	}
	prepare := func(column string) *importer.Report[customerInput] {
		t.Helper()
		mapper, err := profile.Bind(map[string]string{"ref": "code", column: "name"})
		if err != nil {
			t.Fatal(err)
		}
		report, err := importer.Prepare(ctx, run, mapper)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	full := prepare("full_name")
	display := prepare("display_name")
	saved, err := importer.OpenReport[customerInput](ctx, run, full.ID())
	if err != nil {
		t.Fatal(err)
	}
	rows, err := saved.Rows(ctx, 0, 2)
	if err != nil || len(rows) != 2 || rows[0].Value != (customerInput{"0007", "Deniz Yılmaz"}) || rows[1].Value.Name != "Ada Güneş" {
		t.Fatal(rows, err)
	}
	rows, err = display.Rows(ctx, 0, 2)
	if err != nil || len(rows) != 2 || rows[0].Value != (customerInput{"0007", "Deniz 🌊"}) || len(rows[1].Issues) != 1 || rows[1].Issues[0].Source != "display_name" {
		t.Fatal(rows, err)
	}
	raw, err := run.Rows(ctx, 0, 1)
	if err != nil || len(raw) != 1 || raw[0].Fields["display_name"].Raw != " Deniz 🌊 " {
		t.Fatal(raw, err)
	}
}
