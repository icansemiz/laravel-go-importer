package importer_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func contactMapper(t *testing.T) *importer.Mapper[contact] {
	t.Helper()
	m, err := contacts().Bind(map[string]string{"mail": "email", "flag": "active"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func person(email string) reader.Record {
	return reader.Record{Fields: map[string]reader.Value{"mail": {Raw: email}}}
}

func people() importer.Target[contact, string] {
	return importer.Target[contact, string]{
		Key:   func(v contact) (string, bool) { return v.Email, v.Email != "" },
		Load:  func(context.Context, []string) (map[string]contact, error) { return nil, nil },
		Write: func(context.Context, []importer.Change[contact, string]) error { return nil },
	}
}

func TestRepeatedIdentityAcrossBatches(t *testing.T) {
	ctx := newApp(t).Context()
	target := people()
	target.BatchSize = 1
	var lookedUp []string
	target.Load = func(ctx context.Context, keys []string) (map[string]contact, error) {
		if len(keys) > 1 {
			t.Fatal("batch size exceeded")
		}
		lookedUp = append(lookedUp, keys...)
		return nil, nil
	}
	invalid := person("foo@example.com")
	invalid.Fields["flag"] = reader.Value{Raw: "not-a-boolean"}
	src := readertest.New(person(" Foo@EXAMPLE.COM "), person("x@example.com"), person(""), person("y@example.com"), invalid)
	plan, err := importer.Preview(ctx, contactMapper(t), src, target)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Summary() != (importer.Summary{Read: 5, New: 2, Rejected: 3}) || !slices.Equal(lookedUp, []string{"x@example.com", "y@example.com"}) {
		t.Fatalf("summary=%v loaded=%v", plan.Summary(), lookedUp)
	}
	bad := plan.Errors(0, 5)
	if len(bad) != 3 || bad[0].Issues[0].Code != "duplicate_key" || bad[1].Issues[len(bad[1].Issues)-1].Code != "invalid_key" ||
		len(bad[2].Issues) != 2 || bad[2].Issues[1].Code != "duplicate_key" {
		t.Fatalf("issues=%+v", bad)
	}
	if len(plan.Changes(0, 0)) != 0 || len(plan.Errors(0, -1)) != 0 || len(plan.Changes(5, 1)) != 0 {
		t.Fatal("out-of-range page")
	}
	if writes, err := plan.ApplyValid(ctx); err != nil || writes.Written != 2 {
		t.Fatalf("writes=%+v err=%v", writes, err)
	}
}

func TestCompositeKeysDoNotCollide(t *testing.T) {
	ctx := newApp(t).Context()
	type key struct{ Region, Ref string }
	target := importer.Target[contact, key]{
		Key: func(v contact) (key, bool) {
			if v.Active {
				return key{"eu|north", "42"}, true
			}
			return key{"eu", "north|42"}, true
		},
		Load: func(context.Context, []key) (map[key]contact, error) { return nil, nil },
	}
	first, second := person("a@example.com"), person("b@example.com")
	second.Fields["flag"] = reader.Value{Raw: "false"}
	plan, err := importer.Preview(ctx, contactMapper(t), readertest.New(first, second), target)
	if err != nil || plan.Summary().New != 2 {
		t.Fatalf("plan=%v err=%v", plan, err)
	}
	if _, err := plan.Apply(ctx); err == nil {
		t.Fatal("approved a read-only preview")
	}
}

func TestNoPreviewAfterReadOrCloseFailure(t *testing.T) {
	ctx := newApp(t).Context()
	m := contactMapper(t)
	target := people()
	target.Load = func(context.Context, []string) (map[string]contact, error) {
		t.Fatal("target queried after source failure")
		return nil, nil
	}
	for _, closeOnly := range []bool{false, true} {
		src := readertest.New(person("ok@example.org"))
		if closeOnly {
			src.CloseErr = io.ErrUnexpectedEOF
		} else {
			src.Err = io.ErrUnexpectedEOF
		}
		plan, err := importer.Preview(ctx, m, src, target)
		if plan != nil || !errors.Is(err, io.ErrUnexpectedEOF) || src.CloseCalls != 1 {
			t.Fatalf("plan=%v err=%v closes=%d", plan, err, src.CloseCalls)
		}
	}
	if plan, err := importer.Preview(ctx, m, nil, target); plan != nil || err == nil {
		t.Fatal("accepted nil reader")
	}
	if plan, err := importer.Preview(ctx, m, readertest.New(), target); err != nil || plan.Summary() != (importer.Summary{}) {
		t.Fatal("empty input failed")
	}
}

func TestInvalidTargetClosesSource(t *testing.T) {
	ctx := newApp(t).Context()
	m := contactMapper(t)
	src := readertest.New()
	src.CloseErr = io.ErrClosedPipe
	target := people()
	target.BatchSize = -2
	if p, err := importer.Preview(ctx, m, src, target); p != nil || !errors.Is(err, src.CloseErr) || src.CloseCalls != 1 {
		t.Fatalf("plan=%v err=%v", p, err)
	}
	unstable := importer.Target[contact, any]{
		Key:  func(c contact) (any, bool) { return c.Email, true },
		Load: func(context.Context, []any) (map[any]contact, error) { return nil, nil },
	}
	if p, err := importer.Preview(ctx, m, readertest.New(), unstable); p != nil || err == nil {
		t.Fatal("accepted unstable key")
	}
}

func TestPreviewPropagatesValidationAndTargetFailures(t *testing.T) {
	ctx := newApp(t).Context()
	src := readertest.New(person("a@example.com"))
	target := people()
	target.Load = func(context.Context, []string) (map[string]contact, error) { return nil, errOffline }
	if plan, err := importer.Preview(ctx, contactMapper(t), src, target); plan != nil || !errors.Is(err, errOffline) {
		t.Fatalf("load error: %v", err)
	}
	checked := checkedMapper(t)
	rows := readertest.New(reader.Record{Fields: map[string]reader.Value{"person": {Raw: "Ada"}}})
	dest := importer.Target[checkedInput, string]{
		Key:  func(c checkedInput) (string, bool) { return c.Name, true },
		Load: func(context.Context, []string) (map[string]checkedInput, error) { return nil, nil },
	}
	if plan, err := importer.Preview(ctx, checked, rows, dest); plan != nil || !errors.Is(err, errOffline) || rows.CloseCalls != 1 {
		t.Fatalf("rule error: %v", err)
	}
}

func TestCanceledPreviewDuringLookup(t *testing.T) {
	for _, batchSize := range []int{1, 2} {
		ctx, cancel := context.WithCancel(newApp(t).Context())
		target := people()
		target.BatchSize = batchSize
		target.Load = func(context.Context, []string) (map[string]contact, error) { cancel(); return nil, nil }
		plan, err := importer.Preview(ctx, contactMapper(t), readertest.New(person("a@example.org"), person("b@example.org")), target)
		cancel()
		if plan != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("plan=%v err=%v", plan, err)
		}
	}
}

func TestOneApprovalAcrossCopies(t *testing.T) {
	ctx := newApp(t).Context()
	target := people()
	var writes atomic.Int32
	target.Write = func(ctx context.Context, batch []importer.Change[contact, string]) error {
		writes.Add(1)
		batch[0].Fields[0] = "tampered"
		return nil
	}
	plan, err := importer.Preview(ctx, contactMapper(t), readertest.New(person("a@example.org")), target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Apply(newApp(t).Context()); err == nil {
		t.Fatal("applied in another app")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := plan.Apply(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	copyOfPlan := *plan
	done := make(chan error, 2)
	for _, p := range []*importer.Plan[contact, string]{plan, &copyOfPlan} {
		go func() { _, err := p.Apply(ctx); done <- err }()
	}
	first, second := <-done, <-done
	if first == nil {
		first, second = second, first
	}
	if !errors.Is(first, importer.ErrPlanUsed) || second != nil || writes.Load() != 1 || plan.Changes(0, 1)[0].Fields[0] == "tampered" {
		t.Fatalf("approvals=%v %v writes=%d", first, second, writes.Load())
	}
}
