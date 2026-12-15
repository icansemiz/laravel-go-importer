package reconcile_test

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/icansemiz/laravel-go-importer/internal/reconcile"
	"go.laravel.com/numeric"
)

func TestManagedFields(t *testing.T) {
	type input struct {
		Amount  numeric.Decimal `json:"amount,omitempty"`
		At      time.Time       `json:"at"`
		Enabled bool
		Notes   string
		Raw     []byte `json:"-"`
	}
	names := []string{"amount", "at", "Enabled"}
	fields, err := reconcile.Compile[input](names)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 15, 0, 0, 0, time.UTC)
	before := input{numeric.MustParse("12.0"), at, true, "not owned", []byte("private")}
	after := input{Amount: numeric.MustParse("12.00"), At: at.In(time.FixedZone("local", 3600)), Enabled: true}
	if changed := fields.Changes(before, after, true); len(changed) != 0 {
		t.Errorf("false differences: %v", changed)
	}
	if projected := fields.Project(before); projected.Notes != "" || projected.Raw != nil || !projected.Enabled {
		t.Errorf("projection: %+v", projected)
	}
	after.Amount = numeric.MustParse("12.01")
	after.Enabled = false
	if got := fields.Changes(before, after, true); !slices.Equal(got, []string{"amount", "Enabled"}) {
		t.Errorf("changed=%v", got)
	}
	if got := fields.Changes(input{}, input{}, false); !slices.Equal(got, names) {
		t.Errorf("insert=%v", got)
	}
}

func TestUnsupportedShapes(t *testing.T) {
	type bad struct {
		X string
		Y int `json:"X"`
	}
	if _, err := reconcile.Compile[bad]([]string{"X"}); err == nil {
		t.Fatal("ambiguous fields were accepted")
	}
	type mutable struct{ Notes []string }
	for _, name := range []string{"Notes", "Unknown"} {
		if _, err := reconcile.Compile[mutable]([]string{name}); err == nil {
			t.Errorf("accepted field %s", name)
		}
	}
}

func TestStableKeys(t *testing.T) {
	type key struct {
		Store int64
		Parts [2]string
	}
	type unsafe struct{ ID any }
	if !reconcile.StableKey(reflect.TypeFor[key]()) || reconcile.StableKey(reflect.TypeFor[unsafe]()) {
		t.Fatal("wrong composite key classification")
	}
}
