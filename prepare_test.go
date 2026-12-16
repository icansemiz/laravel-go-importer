package importer

import (
	"testing"

	"github.com/icansemiz/laravel-go-importer/transform"
)

func TestPreparationRejectsAmbiguousOrUnsupportedFields(t *testing.T) {
	type ambiguous struct {
		A     string
		Other string `json:"A"`
	}
	type unsupported struct {
		Ignore string `json:"-"`
		List   []string
	}
	a := Profile[ambiguous]{"A": Assign(transform.String(), func(x *ambiguous, s string) { x.A = s })}
	m, err := a.Bind(map[string]string{"value": "A"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compileLayout(m, nil); err == nil {
		t.Fatal("ambiguous field")
	}
	for _, key := range []string{"Ignore", "List"} {
		p := Profile[unsupported]{key: Assign(transform.String(), func(x *unsupported, s string) { x.List = []string{s} })}
		m, err := p.Bind(map[string]string{"value": key})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := compileLayout(m, nil); err == nil {
			t.Fatal(key)
		}
	}
}

func TestPruneDescription(t *testing.T) {
	if (pruneCommand{}).Description() == "" {
		t.Fatal("missing maintenance command description")
	}
}
