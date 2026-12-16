package integration_test

import (
	"context"
	stdcsv "encoding/csv"
	"errors"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/storage"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader/csv"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func stageCatalogCSV(ctx context.Context, path string, target importer.Target[productInput, string]) (*importer.Run[productInput, string], error) {
	mapping := map[string]string{"urun_kodu": "sku", "birim_fiyat": "price_minor", "adet": "stock"}
	mapper, err := productProfile().Bind(mapping)
	if err != nil {
		return nil, err
	}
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
	return importer.Stage(ctx, identity(), mapper, src, target)
}

func TestCSVCatalogFromStorage(t *testing.T) {
	client, rows := catalog(t, laraveltest.FakeDisk())
	ctx := client.Context()
	const path = "imports/catalog.csv"
	data, err := os.ReadFile("testdata/catalog.csv")
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Put(ctx, path, data); err != nil {
		t.Fatal(err)
	}
	target := catalogTarget("magaza-1", "acme", 1)
	for pass, want := range []importer.Summary{
		{Read: 6, New: 1, Changed: 1, Unchanged: 1, Rejected: 3},
		{Read: 6, Unchanged: 3, Rejected: 3},
	} {
		memory, err := importer.Preview(ctx, catalogMapper(t), readertest.New(rows...), target)
		if err != nil {
			t.Fatal(err)
		}
		run, err := stageCatalogCSV(ctx, path, target)
		if err != nil {
			t.Fatal(err)
		}
		info, err := run.Info(ctx)
		if err != nil || info.Summary != want || memory.Summary() != want {
			t.Fatalf("pass %d: CSV=%+v memory=%+v err=%v", pass+1, info.Summary, memory.Summary(), err)
		}
		checkCSVReport(t, ctx, run, memory)
		if _, err := run.Apply(ctx); !errors.Is(err, importer.ErrRejectedRows) {
			t.Fatal(err)
		}
		if pass == 0 {
			client.AssertDatabaseCount("products", 3)
			for _, p := range initialProducts() {
				client.AssertDatabaseHas("products", p)
			}
		}
		result, err := run.ApplyValid(ctx)
		if err != nil || result != (importer.Applied{Written: want.Changed + want.New}) {
			t.Fatal(result, err)
		}
		client.AssertDatabaseCount("products", 4)
		client.AssertDatabaseHas("products", db.Values{"sku": "A-01", "price_minor": 13950, "stock": 8})
		client.AssertDatabaseHas("products", db.Values{"sku": "0007", "price_minor": 2490, "stock": 3})
		client.AssertDatabaseHas("products", initialProducts()[1])
		client.AssertDatabaseHas("products", initialProducts()[2])
	}
}

func checkCSVReport(t *testing.T, ctx context.Context, run *importer.Run[productInput, string], memory *importer.Plan[productInput, string]) {
	t.Helper()
	got, err := run.Changes(ctx, 0, 6)
	want := memory.Changes(0, 6)
	if err != nil || len(got) != len(want) {
		t.Fatal(got, want, err)
	}
	for i, change := range got {
		want[i].Position.Line = want[i].Position.Number + 1
		if !reflect.DeepEqual(change, want[i]) {
			t.Fatalf("CSV=%+v memory=%+v", change, want[i])
		}
	}

	issues, err := run.Errors(ctx, 0, 6)
	expected := memory.Errors(0, 6)
	if err != nil || len(issues) != 3 || len(expected) != 3 {
		t.Fatal(issues, expected, err)
	}
	for i := range expected {
		expected[i].Position.Line = expected[i].Position.Number + 1
	}
	expected[0].Issues[0].Source = "adet"
	if !reflect.DeepEqual(issues, expected) {
		t.Fatalf("CSV=%+v memory=%+v", issues, expected)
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
			target := catalogTarget("magaza-1", "acme", 1)
			target.Load = func(context.Context, []string) (map[string]productInput, error) {
				t.Fatal("looked up products before clean completion")
				return nil, nil
			}
			run, err := stageCatalogCSV(ctx, "products.csv", target)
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
	run, err := stageCatalogCSV(ctx, "products.csv", catalogTarget("magaza-1", "acme", 2))
	if err != nil {
		t.Fatal(err)
	}
	issues, err := run.Errors(ctx, 0, 5)
	if err != nil || len(issues) != 1 || issues[0].Position.Number != 2 || issues[0].Position.Line != 4 || issues[0].Issues[0].Code != "invalid_stock" {
		t.Fatal(issues, err)
	}
	if result, err := run.ApplyValid(ctx); err != nil || result.Written != 1 {
		t.Fatal(result, err)
	}
	client.AssertDatabaseHas("products", db.Values{"store_id": "magaza-1", "supplier_id": "acme", "sku": "0007", "price_minor": 2490, "stock": 0})
	client.AssertDatabaseCount("products", 4)
}

func TestCSVHeaderOnlyLeavesProductsAlone(t *testing.T) {
	client, _ := catalog(t, laraveltest.FakeDisk())
	ctx := client.Context()
	if err := storage.Put(ctx, "products.csv", []byte("urun_kodu;birim_fiyat;adet\n")); err != nil {
		t.Fatal(err)
	}
	run, err := stageCatalogCSV(ctx, "products.csv", catalogTarget("magaza-1", "acme", 1))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := run.Info(ctx); err != nil || info.Summary != (importer.Summary{}) {
		t.Fatal(info, err)
	}
	if result, err := run.Apply(ctx); err != nil || result != (importer.Applied{}) {
		t.Fatal(result, err)
	}
	client.AssertDatabaseCount("products", 3)
	for _, p := range initialProducts() {
		client.AssertDatabaseHas("products", p)
	}
}
