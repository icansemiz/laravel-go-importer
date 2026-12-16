package integration_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
	"github.com/icansemiz/laravel-go-importer/transform"
	"go.laravel.com/db"
)

const scope = "store-1/acme"

func catalogMapper(t testing.TB) *importer.Mapper[productInput] {
	t.Helper()
	m, err := productProfile().Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRawRowsCanBePreparedAgain(t *testing.T) {
	c, rows := catalog(t)
	ctx := c.Context()
	original := &rows[1]
	original.Position = reader.Position{Number: 2, Line: 17, Path: "sheet-1"}
	original.Fields["exact"] = reader.Value{Kind: reader.Number, Raw: "1234567.8900"}
	original.Fields["alternate"] = reader.Value{Raw: "  0009 "}
	original.Fields["null"] = reader.Value{Kind: reader.Null}
	original.Fields["empty"] = reader.Value{}
	original.Fields["boolean"] = reader.Value{Kind: reader.Boolean, Raw: "false"}
	src := readertest.New(rows...)
	run, err := importer.Stage(ctx, scope, src)
	if err != nil || src.CloseCalls != 1 {
		t.Fatal(err, src.CloseCalls)
	}
	raw, err := run.Rows(ctx, 1, 1)
	if err != nil || len(raw) != 1 || !reflect.DeepEqual(raw[0], *original) {
		t.Fatal(raw, err)
	}
	info, err := run.Info(ctx)
	if err != nil || info.Read != 6 || len(info.SourceHash) != 64 {
		t.Fatal(info, err)
	}
	c.AssertDatabaseCount("importer_rows", 6)
	first, err := importer.Prepare(ctx, run, catalogMapper(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, e := first.Summary(ctx); e != nil || got != (importer.Summary{Read: 6, Valid: 5, Invalid: 1}) {
		t.Fatal(got, e)
	}
	if d, e := first.Duplicates(ctx, 0, 20); e != nil || len(d) != 0 {
		t.Fatal(d, e)
	}
	keyed, err := db.SelectOne[int](ctx, "select count(*) from importer_rows where key_hash<>''")
	if err != nil || keyed != 0 {
		t.Fatal(keyed, err)
	}
	profile := productProfile()
	profile["sku"] = profile["sku"].Default(reader.Value{Raw: "0009"})
	m, err := profile.Bind(map[string]string{"alternate": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := importer.Prepare(ctx, run, m, importer.Unique("sku"))
	if err != nil || second.ID() == first.ID() {
		t.Fatal(err)
	}
	if got, e := second.Summary(ctx); e != nil || got != (importer.Summary{Read: 6, Valid: 5, Invalid: 1, Duplicates: 6}) {
		t.Fatal(got, e)
	}
	dup, err := second.Duplicates(ctx, 1, 1)
	if err != nil || len(dup) != 1 || dup[0].Value.SKU != "0009" || dup[0].Position.Number != 2 || !dup[0].Duplicate {
		t.Fatal(dup, err)
	}
	rejected, err := second.Errors(ctx, 0, 5)
	if err != nil || len(rejected) != 1 || !rejected[0].Duplicate || rejected[0].Position.Number != 4 || rejected[0].Value != (productInput{}) {
		t.Fatal(rejected, err)
	}
	old, err := first.Rows(ctx, 1, 1)
	if err != nil || len(old) != 1 || old[0].Duplicate || old[0].Value.SKU != "0007" {
		t.Fatal(old, err)
	}
	raw, err = run.Rows(ctx, 1, 1)
	if err != nil || len(raw) != 1 || !reflect.DeepEqual(raw[0], *original) {
		t.Fatal(raw, err)
	}
	if now, e := run.Info(ctx); e != nil || now != info {
		t.Fatal(now, e)
	}
	c.AssertDatabaseCount("importer_rows", 18)
	for _, p := range initialProducts() {
		c.AssertDatabaseHas("products", p)
	}
}

func TestUniqueUsesConvertedCompositeKeys(t *testing.T) {
	c, _ := catalog(t)
	ctx := c.Context()
	src := readertest.New(product(" 0007 ", "12,3", "8"), product("0007", "12,30", "3"),
		product("0007", "12,31", "2"), product("0007", "bad", "2"), product("0007", "bad", "2"), product("7", "12,30", "3"))
	run, err := importer.Stage(ctx, scope, src)
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, catalogMapper(t), importer.Unique("sku", "price_minor"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := report.Summary(ctx)
	if err != nil || got != (importer.Summary{Read: 6, Valid: 4, Invalid: 2, Duplicates: 2}) {
		t.Fatal(got, err)
	}
	d, err := report.Duplicates(ctx, 0, 10)
	if err != nil || len(d) != 2 || d[0].Position.Number != 1 || d[1].Position.Number != 2 || d[0].Value.PriceMinor != 1230 {
		t.Fatal(d, err)
	}
}

func TestRepeatedTupleHasUnambiguousBoundaries(t *testing.T) {
	type entry struct {
		A       string
		B       string
		Private string
	}
	profile := importer.Profile[entry]{
		"A": importer.Assign(transform.String(strings.ToLower), func(p *entry, v string) { p.A = v; p.Private = "not mapped" }),
		"B": importer.Assign(transform.String(), func(p *entry, v string) { p.B = v }),
	}
	m, err := profile.Bind(map[string]string{"code": "A", "quantity": "B"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := catalog(t)
	ctx := c.Context()
	run, err := importer.Stage(ctx, scope, readertest.New(product("x|y", "", "z"), product("x", "", "y|z"), product("X", "", "y|z")))
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, m, importer.Unique("A", "B"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := report.Rows(ctx, 0, 5)
	if err != nil || len(rows) != 3 || rows[0].Duplicate || !rows[1].Duplicate || !rows[2].Duplicate || rows[0].Value.Private != "" {
		t.Fatal(rows, err)
	}
}

func TestRunAccessAndExpiry(t *testing.T) {
	c, rows := catalog(t)
	other, _ := catalog(t)
	c.Freeze()
	ctx := c.Context()
	run, err := importer.Stage(ctx, scope, readertest.New(rows...))
	if err != nil {
		t.Fatal(err)
	}
	c.Travel(23 * time.Hour)
	report, err := importer.Prepare(ctx, run, catalogMapper(t))
	if err != nil {
		t.Fatal(err)
	}
	second, err := importer.Stage(ctx, scope, readertest.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := importer.OpenRun(ctx, run.ID(), "different"); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := importer.OpenRun(ctx, report.ID(), scope); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := importer.OpenReport[productInput](ctx, second, report.ID()); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := importer.OpenReport[struct{}](ctx, run, report.ID()); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := run.Rows(other.Context(), 0, 1); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := report.Rows(other.Context(), 0, 1); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	c.Command("importer:prune").AssertSuccessful().AssertOutputContains("Removed 0")
	c.Travel(time.Hour)
	if _, err := run.Info(ctx); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	if _, err := report.Errors(ctx, 0, 1); !errors.Is(err, importer.ErrRunUnavailable) {
		t.Fatal(err)
	}
	c.Command("importer:prune").AssertSuccessful().AssertOutputContains("Removed 2")
	c.AssertDatabaseCount("importer_rows", 0)
	c.AssertDatabaseCount("importer_runs", 1)
	if page, err := second.Rows(ctx, 0, 10); err != nil || len(page) != 0 {
		t.Fatal(page, err)
	}
}
