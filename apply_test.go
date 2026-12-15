package importer_test

import (
	"context"
	"errors"
	"testing"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
)

func TestContactPreviewWritesChangesOnce(t *testing.T) {
	ctx := newApp(t).Context()
	data := map[string]contact{
		"old@example.org":    {"old@example.org", false},
		"same@example.org":   {"same@example.org", true},
		"absent@example.org": {"absent@example.org", false},
	}
	target := people()
	target.Load = func(ctx context.Context, keys []string) (map[string]contact, error) {
		found := make(map[string]contact)
		for _, id := range keys {
			if row, ok := data[id]; ok {
				found[id] = row
			}
		}
		return found, nil
	}
	writes := 0
	target.Write = func(ctx context.Context, batch []importer.Change[contact, string]) error {
		for _, item := range batch {
			data[item.Key] = item.After
			writes++
		}
		return nil
	}
	mapper := contactMapper(t)
	rows := []reader.Record{person("new@example.org"), person("old@example.org"), person("same@example.org"), person("bad")}
	plan, err := importer.Preview(ctx, mapper, readertest.New(rows...), target)
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.Summary(); got != (importer.Summary{Read: 4, New: 1, Changed: 1, Unchanged: 1, Rejected: 1}) {
		t.Fatalf("summary=%v", got)
	}
	if _, err := plan.Apply(ctx); !errors.Is(err, importer.ErrRejectedRows) || writes != 0 {
		t.Fatalf("strict approval wrote %d records: %v", writes, err)
	}
	if _, err := plan.ApplyValid(ctx); err != nil || writes != 2 || len(data) != 4 || !data["old@example.org"].Active {
		t.Fatalf("target=%v writes=%d error=%v", data, writes, err)
	}
	again, err := importer.Preview(ctx, mapper, readertest.New(rows...), target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.ApplyValid(ctx); err != nil || writes != 2 || again.Summary().Unchanged != 3 {
		t.Fatalf("repeat: writes=%d error=%v", writes, err)
	}
}

func TestInterruptedApprovalReportsCommittedBatches(t *testing.T) {
	for _, test := range []struct {
		name string
		want error
	}{
		{"lookup failure", errOffline},
		{"new key claimed", importer.ErrTargetChanged},
		{"write failure", errOffline},
		{"canceled after batch", context.Canceled},
		{"canceled during lookup", context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(newApp(t).Context())
			defer cancel()
			target := people()
			target.BatchSize = 1
			committed := 0
			target.Load = func(_ context.Context, keys []string) (map[string]contact, error) {
				if committed == 1 {
					switch test.name {
					case "lookup failure":
						return nil, errOffline
					case "new key claimed":
						return map[string]contact{keys[0]: {Email: keys[0]}}, nil
					case "canceled during lookup":
						cancel()
					}
				}
				return nil, nil
			}
			target.Write = func(_ context.Context, changes []importer.Change[contact, string]) error {
				if committed == 1 && test.name == "write failure" {
					return errOffline
				}
				committed += len(changes)
				if test.name == "canceled after batch" {
					cancel()
				}
				return nil
			}
			src := readertest.New(person("a@example.org"), person("b@example.org"), person("c@example.org"))
			plan, err := importer.Preview(ctx, contactMapper(t), src, target)
			if err != nil {
				t.Fatal(err)
			}
			result, err := plan.Apply(ctx)
			if !errors.Is(err, test.want) || result != (importer.Applied{Written: 1, Remaining: 2}) || committed != 1 {
				t.Fatalf("committed=%d result=%v err=%v", committed, result, err)
			}
			if _, err := plan.Apply(context.WithoutCancel(ctx)); !errors.Is(err, importer.ErrPlanUsed) {
				t.Fatalf("replayed: %v", err)
			}
		})
	}
}
