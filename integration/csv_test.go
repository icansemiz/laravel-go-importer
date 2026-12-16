package integration_test

import (
	"context"
	stdcsv "encoding/csv"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader/csv"
)

func stageCatalogCSV(ctx context.Context, path string) (*importer.Run, error) {
	mapping := map[string]string{"urun_kodu": "sku", "birim_fiyat": "price_minor", "adet": "stock"}
	file, err := storage.ReadStream(ctx, path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	src, err := csv.New(ctx, file, csv.Options{
		Delimiter:       ';',
		RequiredHeaders: slices.Sorted(maps.Keys(mapping)),
		MaxBytes:        64 << 20,
		MaxRecordBytes:  64 << 10,
		MaxColumns:      32,
	})
	if err != nil {
		return nil, err
	}
	return importer.Stage(ctx, scope, src)
}

func csvMapper(t testing.TB) *importer.Mapper[productInput] {
	t.Helper()
	m, err := productProfile().Bind(map[string]string{"urun_kodu": "sku", "birim_fiyat": "price_minor", "adet": "stock"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestCSVCatalogFromStorage(t *testing.T) {
	client, _ := catalog(t, laraveltest.FakeDisk())
	ctx := client.Context()
	data, err := os.ReadFile("testdata/catalog.csv")
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Put(ctx, "products.csv", data); err != nil {
		t.Fatal(err)
	}
	run, err := stageCatalogCSV(ctx, "products.csv")
	if err != nil {
		t.Fatal(err)
	}
	report, err := importer.Prepare(ctx, run, csvMapper(t), importer.Unique("sku"))
	if err != nil {
		t.Fatal(err)
	}
	summary, err := report.Summary(ctx)
	if err != nil || summary != (importer.Summary{Read: 6, Valid: 5, Invalid: 1, Duplicates: 2}) {
		t.Fatal(summary, err)
	}
	rows, err := report.Rows(ctx, 0, 10)
	if err != nil || len(rows) != 6 || rows[1].Value.SKU != "0007" || rows[1].Value.PriceMinor != 2490 || rows[3].Issues[0].Source != "adet" || !rows[4].Duplicate || !rows[5].Duplicate {
		t.Fatal(rows, err)
	}
	client.AssertDatabaseCount("products", 3)
	for _, p := range initialProducts() {
		client.AssertDatabaseHas("products", p)
	}
}

func TestCSVFailuresLeaveNoStagingData(t *testing.T) {
	const header = "urun_kodu;birim_fiyat;adet\n"
	const row = "0007;24,90;3\n"
	for _, test := range []struct {
		name, data string
		want       error
	}{
		{"missing file", "", fs.ErrNotExist},
		{"missing header", "urun_kodu;adet\n", csv.ErrHeader},
		{"duplicate header", "urun_kodu;birim_fiyat;adet;adet\n", csv.ErrHeader},
		{"partial last record", header + row + "private;\"24,90;3", stdcsv.ErrQuote},
		{"wrong width", header + row + "private;12\n", stdcsv.ErrFieldCount},
		{"invalid encoding", header + row + "private;\xff;2\n", csv.ErrInvalidUTF8},
		{"oversized record", header + row + strings.Repeat("x", 64<<10) + ";1;2", csv.ErrRecordTooLarge},
		{"record count", header + strings.Repeat(row, 7), importer.ErrRecordLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, _ := catalog(t, laraveltest.FakeDisk())
			ctx := client.Context()
			if test.data != "" {
				if err := storage.Put(ctx, "products.csv", []byte(test.data)); err != nil {
					t.Fatal(err)
				}
			}
			run, err := stageCatalogCSV(ctx, "products.csv")
			if run != nil || !errors.Is(err, test.want) || strings.Contains(err.Error(), "private") {
				t.Fatal(run, err)
			}
			client.AssertDatabaseCount("importer_runs", 0)
			client.AssertDatabaseCount("importer_rows", 0)
			client.AssertDatabaseCount("products", 3)
			for _, p := range initialProducts() {
				client.AssertDatabaseHas("products", p)
			}
		})
	}
}

func TestCSVUsesNamedFieldsAndTrustedScope(t *testing.T) {
	client, _ := catalog(t, laraveltest.FakeDisk())
	ctx := client.Context()
	const data = "\uFEFF\"adet\";store_id;urun_kodu;birim_fiyat;notes\r\n" +
		"0;magaza-2;0007;24,90;\"line one;\r\nline two\"\r\n" +
		"-1;magaza-2;bad;1,00;ignored\r\n"
	if err := storage.Put(ctx, "products.csv", []byte(data)); err != nil {
		t.Fatal(err)
	}
	run, err := stageCatalogCSV(ctx, "products.csv")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := run.Rows(ctx, 0, 10)
	if err != nil || len(raw) != 2 || raw[0].Fields["store_id"].Raw != "magaza-2" || raw[0].Fields["notes"].Raw != "line one;\nline two" || raw[1].Fields["adet"].Raw != "-1" {
		t.Fatal(raw, err)
	}
	report, err := importer.Prepare(ctx, run, csvMapper(t))
	if err != nil {
		t.Fatal(err)
	}
	issues, err := report.Errors(ctx, 0, 5)
	if err != nil || len(issues) != 1 || issues[0].Position.Number != 2 || issues[0].Position.Line != 4 || issues[0].Issues[0].Code != "invalid_stock" {
		t.Fatal(issues, err)
	}
	client.AssertDatabaseCount("products", 3)
	for _, p := range initialProducts() {
		client.AssertDatabaseHas("products", p)
	}
}

func TestCSVHeaderOnlyLeavesProductsAlone(t *testing.T) {
	client, _ := catalog(t, laraveltest.FakeDisk())
	ctx := client.Context()
	if err := storage.Put(ctx, "products.csv", []byte("urun_kodu;birim_fiyat;adet\n")); err != nil {
		t.Fatal(err)
	}
	run, err := stageCatalogCSV(ctx, "products.csv")
	if err != nil {
		t.Fatal(err)
	}
	if info, err := run.Info(ctx); err != nil || info.Read != 0 {
		t.Fatal(info, err)
	}
	report, err := importer.Prepare(ctx, run, csvMapper(t), importer.Unique("sku"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := report.Summary(ctx); err != nil || got != (importer.Summary{}) {
		t.Fatal(got, err)
	}
	client.AssertDatabaseCount("products", 3)
	for _, p := range initialProducts() {
		client.AssertDatabaseHas("products", p)
	}
}
