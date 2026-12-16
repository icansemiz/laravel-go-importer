package integration_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
	"github.com/icansemiz/laravel-go-importer/transform"
)

type productInput struct {
	SKU        string `json:"sku"`
	PriceMinor int64  `json:"price_minor"`
	Stock      int64  `json:"stock"`
}

func (p *productInput) Rules() validation.Rules {
	return validation.For(p,
		rule.Field(&p.SKU, rule.Required),
		rule.Field(&p.PriceMinor, rule.Min(0)),
		rule.Field(&p.Stock, rule.Min(0)),
	)
}

func productProfile() importer.Profile[productInput] {
	return importer.Profile[productInput]{
		"sku":         importer.Assign(transform.String(strings.TrimSpace), func(p *productInput, v string) { p.SKU = v }),
		"price_minor": importer.Assign(transform.MinorUnits(',', 2), func(p *productInput, v int64) { p.PriceMinor = v }),
		"stock":       importer.Assign(transform.Integer, func(p *productInput, v int64) { p.Stock = v }),
	}
}

func TestOneProductProfileAcrossSources(t *testing.T) {
	ctx := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{importer.New()}}).Context()
	profile := productProfile()
	for _, source := range []struct {
		code, price, stock string
		amount             reader.Value
	}{
		{"code", "price", "quantity", reader.Value{Raw: "139,50"}},
		{"urun_kodu", "birim_fiyat", "adet", reader.Value{Raw: "139,50"}},
		{"@sku", "fiyat", "stok", reader.Value{Raw: "139,50"}},
		{"productCode", "unitPrice", "qty", reader.Value{Kind: reader.Number, Raw: "139.50"}},
		{"Ürün Kodu", "Birim Fiyat", "Stok", reader.Value{Raw: "139,50"}},
	} {
		t.Run(source.code, func(t *testing.T) {
			mapper, err := profile.Bind(map[string]string{
				source.code: "sku", source.price: "price_minor", source.stock: "stock",
			})
			if err != nil {
				t.Fatal(err)
			}
			makeRecord := func(code, stock string) reader.Record {
				return reader.Record{Fields: map[string]reader.Value{
					source.code: {Raw: code}, source.price: source.amount, source.stock: {Raw: stock},
					"store_id": {Raw: "wrong-store"}, "supplier_id": {Raw: "other-supplier"},
				}}
			}
			src := readertest.New(makeRecord(" A-01 ", "8"), makeRecord("D-04", "-1"), makeRecord("0007", "0"))
			// The application supplies the store and supplier. Input columns cannot change the scope.
			type key struct{ store, supplier, sku string }
			valid := make(map[key]productInput)
			rejected := 0
			err = mapper.Read(ctx, src, func(result importer.Result[productInput]) error {
				if len(result.Issues) > 0 {
					rejected++
					issue := result.Issues[0]
					if len(result.Issues) != 1 || result.Position.Number != 2 || issue.Source != source.stock || issue.Field != "stock" || issue.Code != "invalid_stock" || issue.Message == "" || result.Value != (productInput{}) {
						t.Errorf("wrong rejection: %+v", result)
					}
					return nil
				}
				valid[key{"magaza-1", "acme", result.Value.SKU}] = result.Value
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if src.CloseCalls != 1 || rejected != 1 || len(valid) != 2 ||
				valid[key{"magaza-1", "acme", "A-01"}] != (productInput{"A-01", 13950, 8}) ||
				valid[key{"magaza-1", "acme", "0007"}] != (productInput{"0007", 13950, 0}) {
				t.Fatalf("valid=%v rejected=%d closed=%d", valid, rejected, src.CloseCalls)
			}
		})
	}
}

func TestCatalogRowValidation(t *testing.T) {
	ctx := laraveltest.New(t, laravel.Options{Packages: []laravel.Package{importer.New()}}).Context()
	mapper, err := productProfile().Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code, price, stock string
		invalid            string
	}{
		{"  ", "1,00", "0", "sku"},
		{"0007", "0", "0", ""},
		{"0007", "-1,00", "2", "price_minor"},
		{"0007", "0,001", "2", "price_minor"},
		{"0007", "0,01", "", "stock"},
		{"0007", "0,01", "9223372036854775808", "stock"},
	} {
		row := product(tc.code, tc.price, tc.stock)
		row.Position = reader.Position{Number: 9, Line: 14, Path: "catalog"}
		result, err := mapper.Map(ctx, row)
		if err != nil || result.Position != row.Position {
			t.Fatalf("position=%+v err=%v", result.Position, err)
		}
		if tc.invalid == "" {
			if len(result.Issues) != 0 || result.Value != (productInput{"0007", 0, 0}) {
				t.Errorf("valid zero values: %+v", result)
			}
		} else if len(result.Issues) != 1 || result.Issues[0].Field != tc.invalid {
			t.Errorf("expected issue for %s, got %+v", tc.invalid, result)
		}
	}
}

func TestMappedCatalogRetainsBothDuplicateRows(t *testing.T) {
	client, records := catalog(t)
	mapper, err := productProfile().Bind(map[string]string{"code": "sku", "price": "price_minor", "quantity": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	var valid []productInput
	var rejected []int64
	before := totalChanges(t, client.Context())
	err = mapper.Read(client.Context(), readertest.New(records...), func(row importer.Result[productInput]) error {
		if len(row.Issues) > 0 {
			rejected = append(rejected, row.Position.Number)
			if row.Issues[0].Code != "invalid_stock" {
				t.Errorf("issue: %+v", row.Issues)
			}
		} else {
			valid = append(valid, row.Value)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []productInput{
		{"A-01", 13950, 8}, {"0007", 2490, 3}, {"C-03", 4500, 2},
		{"E-05", 3000, 4}, {"E-05", 3200, 4},
	}
	if !slices.Equal(valid, want) || !slices.Equal(rejected, []int64{4}) {
		t.Fatalf("valid=%+v, rejected=%v", valid, rejected)
	}
	assertUnchanged(t, client, before)
}

func FuzzProductMapping(f *testing.F) {
	f.Add("Ürün Kodu", " 0007 ", "24,90", "2")
	f.Add("sku", "A", "90071992547409,93", "-1")
	f.Add("", "B", "0", "0")
	f.Add("price", "C", "1,0", "3")
	app := fileApp(f, filepath.Join(f.TempDir(), "mapping.sqlite"))
	defer app.Close()
	fixed := catalogMapper(f)
	f.Fuzz(func(t *testing.T, column, sku, price, stock string) {
		if len(column)+len(sku)+len(price)+len(stock) > 64<<10 {
			return
		}
		mapping := map[string]string{column: "sku", "price": "price_minor", "quantity": "stock"}
		mapper, err := productProfile().Bind(mapping)
		if strings.TrimSpace(column) == "" || len(mapping) != 3 {
			if err == nil {
				t.Fatal("accepted a blank or conflicting column")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		ctx := app.Context(t.Context())
		row := product(sku, price, stock)
		want, err := fixed.Map(ctx, row)
		if err != nil {
			t.Fatal(err)
		}
		code := row.Fields["code"]
		delete(row.Fields, "code")
		row.Fields[column] = code
		got, err := mapper.Map(ctx, row)
		if err != nil {
			t.Fatal(err)
		}
		for i, issue := range want.Issues {
			if issue.Source == "code" {
				want.Issues[i].Source = column
			}
		}
		if got.Value != want.Value || !slices.Equal(got.Issues, want.Issues) || len(got.Issues) > 0 && got.Value != (productInput{}) {
			t.Fatal("renaming a source column changed the mapped value or issues")
		}
	})
}
