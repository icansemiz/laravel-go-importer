package importer_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	"github.com/icansemiz/laravel-go-importer"
	"github.com/icansemiz/laravel-go-importer/reader"
	"github.com/icansemiz/laravel-go-importer/reader/readertest"
	"github.com/icansemiz/laravel-go-importer/transform"
)

type contact struct {
	Email  string `json:"email"`
	Active bool   `json:"active"`
}

func (c *contact) Rules() validation.Rules {
	return validation.For(c, rule.Field(&c.Email, rule.Required, rule.Email))
}

func contacts() importer.Profile[contact] {
	return importer.Profile[contact]{
		"email":  importer.Assign(transform.String(strings.TrimSpace, strings.ToLower), func(c *contact, v string) { c.Email = v }),
		"active": importer.Assign(transform.Boolean, func(c *contact, v bool) { c.Active = v }).Default(reader.Value{Raw: "true"}),
	}
}

func TestProfileRequiresACompleteMapping(t *testing.T) {
	for name, mapping := range map[string]map[string]string{
		"blank source":     {"  ": "email", "flag": "active"},
		"blank target":     {"mail": " ", "flag": "active"},
		"unknown target":   {"mail": "email", "flag": "active", "input": "admin"},
		"duplicate target": {"mail": "email", "work": "email", "flag": "active"},
		"missing mapping":  {"mail": "email"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := contacts().Bind(mapping); err == nil {
				t.Fatal("accepted invalid mapping")
			}
		})
	}
	if _, err := (importer.Profile[string]{}).Bind(nil); err == nil {
		t.Fatal("accepted non-struct input")
	}
	if _, err := (importer.Profile[contact]{}).Bind(nil); err == nil {
		t.Fatal("accepted empty profile")
	}
	bad := contacts()
	bad["active"] = importer.Assign(transform.Boolean, (func(*contact, bool))(nil))
	if _, err := bad.Bind(map[string]string{"flag": "active", "mail": "email"}); err == nil {
		t.Fatal("accepted nil setter")
	}
	var unbound importer.Mapper[contact]
	if _, err := unbound.Map(t.Context(), reader.Record{}); err == nil {
		t.Fatal("accepted unbound mapper")
	}
}

func TestMappingSnapshotAndDefault(t *testing.T) {
	ctx := newApp(t).Context()
	profile := contacts()
	bindings := map[string]string{"mail": "email", "flag": "active"}
	mapper, err := profile.Bind(bindings)
	if err != nil {
		t.Fatal(err)
	}
	clear(profile)
	clear(bindings)
	for _, test := range []struct {
		name   string
		flag   *reader.Value
		active bool
		issue  string
	}{
		{"missing", nil, true, ""},
		{"false", &reader.Value{Kind: reader.Boolean, Raw: "false"}, false, ""},
		{"zero", &reader.Value{Kind: reader.Number, Raw: "0"}, false, ""},
		{"empty", &reader.Value{}, false, "invalid_active"},
		{"null", &reader.Value{Kind: reader.Null}, false, "null_field"},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := reader.Record{Fields: map[string]reader.Value{"mail": {Raw: " Ada@Example.Org "}, "active": {Raw: "false"}}}
			if test.flag != nil {
				row.Fields["flag"] = *test.flag
			}
			result, err := mapper.Map(ctx, row)
			if err != nil {
				t.Fatal(err)
			}
			if test.issue == "" {
				if len(result.Issues) > 0 || result.Value != (contact{"ada@example.org", test.active}) {
					t.Errorf("wrong contact: %+v", result)
				}
			} else if len(result.Issues) != 1 || result.Issues[0].Code != test.issue || result.Value != (contact{}) {
				t.Errorf("unexpected result: %+v", result)
			}
		})
	}
}

func TestCustomConverterAndSafeIssues(t *testing.T) {
	ctx := newApp(t).Context()
	profile := contacts()
	profile["active"] = importer.Assign(func(v reader.Value) (bool, error) {
		if v.Raw == "yes" {
			return true, nil
		}
		return false, fmt.Errorf("private value: %s", v.Raw)
	}, func(c *contact, active bool) { c.Active = active })
	mapper, err := profile.Bind(map[string]string{"mail": "email", "flag": "active"})
	if err != nil {
		t.Fatal(err)
	}
	src := readertest.New(
		reader.Record{Fields: map[string]reader.Value{"flag": {Raw: "secret"}}},
		reader.Record{Fields: map[string]reader.Value{"flag": {Raw: "yes"}, "mail": {Raw: "secret"}}},
		reader.Record{Fields: map[string]reader.Value{"flag": {Raw: "yes"}, "mail": {Raw: "ok@example.org"}}},
	)
	var results []importer.Result[contact]
	err = mapper.Read(ctx, src, func(result importer.Result[contact]) error {
		results = append(results, result)
		return nil
	})
	if err != nil || len(results) != 3 || src.CloseCalls != 1 {
		t.Fatalf("results=%v err=%v closes=%d", results, err, src.CloseCalls)
	}
	if strings.Contains(fmt.Sprint(results), "secret") {
		t.Fatal("unsafe issue text")
	}
	issues := results[0].Issues
	if len(issues) != 2 || issues[0].Source != "flag" || issues[0].Code != "invalid_active" || issues[1].Code != "missing_field" {
		t.Fatalf("conversion issues = %+v", issues)
	}
	if issues = results[1].Issues; len(issues) != 1 || issues[0].Code != "invalid_email" || issues[0].Source != "mail" {
		t.Errorf("validation issues = %+v", issues)
	}
	if results[2].Value != (contact{"ok@example.org", true}) {
		t.Error("valid last row lost")
	}
}

var errOffline = errors.New("validation service unavailable")

type checkedInput struct {
	Name string `json:"name"`
}

func (c *checkedInput) Rules() validation.Rules {
	return validation.For(c, rule.Field(&c.Name, rule.Func(func(context.Context, validation.Field) error {
		return errOffline
	})))
}

func checkedMapper(t *testing.T) *importer.Mapper[checkedInput] {
	t.Helper()
	profile := importer.Profile[checkedInput]{
		"name": importer.Assign(transform.String(), func(c *checkedInput, v string) { c.Name = v }),
	}
	mapper, err := profile.Bind(map[string]string{"person": "name"})
	if err != nil {
		t.Fatal(err)
	}
	return mapper
}

func TestValidationExecutionErrorStopsStream(t *testing.T) {
	ctx := newApp(t).Context()
	mapper := checkedMapper(t)
	src := readertest.New(reader.Record{Fields: map[string]reader.Value{"person": {Raw: "Ada"}}})
	src.CloseErr = errors.New("close failed")
	err := mapper.Read(ctx, src, func(importer.Result[checkedInput]) error {
		t.Fatal("operational failure reported as a row issue")
		return nil
	})
	if !errors.Is(err, errOffline) || !errors.Is(err, src.CloseErr) || src.CloseCalls != 1 {
		t.Fatalf("closes=%d err=%v", src.CloseCalls, err)
	}
}

func TestMappingHonorsCancellationAndVisitorOwnership(t *testing.T) {
	ctx, cancel := context.WithCancel(newApp(t).Context())
	defer cancel()
	profile := contacts()
	profile["email"] = importer.Assign(transform.String(), func(c *contact, v string) {
		c.Email = v
		cancel()
	})
	mapper, err := profile.Bind(map[string]string{"mail": "email", "flag": "active"})
	if err != nil {
		t.Fatal(err)
	}
	empty := readertest.New()
	if err := mapper.Read(ctx, empty, nil); err == nil || empty.CloseCalls != 1 {
		t.Fatalf("nil visitor: %v", err)
	}
	src := readertest.New(reader.Record{Fields: map[string]reader.Value{"mail": {Raw: "ok@example.org"}}})
	err = mapper.Read(ctx, src, func(importer.Result[contact]) error {
		t.Fatal("visited canceled record")
		return nil
	})
	if !errors.Is(err, context.Canceled) || src.CloseCalls != 1 {
		t.Fatalf("closes=%d err=%v", src.CloseCalls, err)
	}
	if _, err := mapper.Map(ctx, reader.Record{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled map: %v", err)
	}
}
