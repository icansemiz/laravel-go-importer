package importer_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func newApp(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{importer.New()},
	}, with...)
}

func TestLimitBelongsToEachLaravelApplication(t *testing.T) {
	unlimited := newApp(t, laraveltest.Env(map[string]string{"IMPORTER_MAX_RECORDS": ""})).Context()
	limited := newApp(t, laraveltest.Env(map[string]string{"IMPORTER_MAX_RECORDS": "1"})).Context()
	other := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{importer.New(func(cfg *importer.Config) { cfg.MaxRecords = 2 })},
	}, laraveltest.Env(map[string]string{"IMPORTER_MAX_RECORDS": "1"})).Context()

	for _, test := range []struct {
		ctx   context.Context
		count int
		err   error
	}{
		{unlimited, 2, nil},
		{limited, 1, importer.ErrRecordLimit},
		{other, 2, nil},
		{limited, 1, importer.ErrRecordLimit},
	} {
		src := readertest.New(reader.Record{}, reader.Record{})
		calls := 0
		err := importer.From(test.ctx).Read(test.ctx, src, func(reader.Record) error {
			calls++
			return nil
		})
		if !errors.Is(err, test.err) || calls != test.count || src.CloseCalls != 1 {
			t.Fatalf("visits=%d closes=%d err=%v, want %d visits, one close and %v", calls, src.CloseCalls, err, test.count, test.err)
		}
	}
}

func TestInvalidLimitPreventsStartup(t *testing.T) {
	app, err := laravel.New(laravel.Options{
		Config:   laraveltest.Config(),
		Env:      config.NewEnv(map[string]string{"IMPORTER_MAX_RECORDS": "-1"}),
		Packages: []laravel.Package{importer.New()},
	})
	if app != nil {
		defer app.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "IMPORTER_MAX_RECORDS") {
		t.Fatalf("startup error = %v", err)
	}
}

func TestReaderAndCloseErrorsSurvive(t *testing.T) {
	ctx := newApp(t).Context()
	src := readertest.New(reader.Record{})
	src.Err = io.ErrUnexpectedEOF
	src.CloseErr = errors.New("close failed")
	visits := 0
	err := importer.From(ctx).Read(ctx, src, func(reader.Record) error {
		visits++
		return nil
	})
	if !errors.Is(err, src.Err) || !errors.Is(err, src.CloseErr) || visits != 1 || src.CloseCalls != 1 {
		t.Fatalf("visits=%d closes=%d err=%v", visits, src.CloseCalls, err)
	}
}

func TestVisitorStopsReading(t *testing.T) {
	ctx := newApp(t).Context()
	src := readertest.New(reader.Record{}, reader.Record{})
	stop := errors.New("invalid data")
	visits := 0
	err := importer.From(ctx).Read(ctx, src, func(reader.Record) error {
		visits++
		return stop
	})
	if !errors.Is(err, stop) || visits != 1 || src.CloseCalls != 1 {
		t.Fatalf("visits=%d closes=%d err=%v", visits, src.CloseCalls, err)
	}
}

type source struct {
	next   func(context.Context) (reader.Record, error)
	closes int
}

func (s *source) Next(ctx context.Context) (reader.Record, error) { return s.next(ctx) }
func (s *source) Close() error {
	s.closes++
	return nil
}

func TestCanceledReadDoesNotDeliverAnotherRecord(t *testing.T) {
	parent := newApp(t).Context()
	for _, cancelFirst := range []bool{true, false} {
		ctx, cancel := context.WithCancel(parent)
		if cancelFirst {
			cancel()
		}
		src := &source{next: func(got context.Context) (reader.Record, error) {
			if cancelFirst {
				t.Error("polled reader after cancellation")
			}
			if importer.From(got) != importer.From(parent) {
				t.Error("lost Laravel application context")
			}
			cancel()
			return reader.Record{Position: reader.Position{Number: 1}}, nil
		}}
		err := importer.From(ctx).Read(ctx, src, func(reader.Record) error {
			t.Error("delivered a record after cancellation")
			return nil
		})
		cancel()
		if !errors.Is(err, context.Canceled) || src.closes != 1 {
			t.Fatalf("cancelFirst=%v closes=%d err=%v", cancelFirst, src.closes, err)
		}
	}
}

func TestRejectsMalformedReaderOutput(t *testing.T) {
	ctx := newApp(t).Context()
	for _, readErr := range []error{nil, io.EOF} {
		src := &source{next: func(context.Context) (reader.Record, error) {
			return reader.Record{Position: reader.Position{Number: 2}}, readErr
		}}
		err := importer.From(ctx).Read(ctx, src, func(reader.Record) error {
			t.Fatal("delivered malformed record")
			return nil
		})
		if err == nil || src.closes != 1 {
			t.Fatalf("closes=%d err=%v", src.closes, err)
		}
	}
}

func TestReadRequiresSourceAndVisitor(t *testing.T) {
	ctx := newApp(t).Context()
	im := importer.From(ctx)
	if err := im.Read(ctx, nil, func(reader.Record) error { return nil }); err == nil {
		t.Error("accepted a nil source")
	}
	src := readertest.New()
	if err := im.Read(ctx, src, nil); err == nil || src.CloseCalls != 1 {
		t.Errorf("closes=%d err=%v", src.CloseCalls, err)
	}
}

func TestEmptySourceStillReportsCloseFailure(t *testing.T) {
	ctx := newApp(t).Context()
	src := readertest.New()
	src.CloseErr = errors.New("close failed")
	err := importer.From(ctx).Read(ctx, src, func(reader.Record) error {
		t.Fatal("unexpected record")
		return nil
	})
	if !errors.Is(err, src.CloseErr) || src.CloseCalls != 1 {
		t.Fatalf("closes=%d err=%v", src.CloseCalls, err)
	}
}
