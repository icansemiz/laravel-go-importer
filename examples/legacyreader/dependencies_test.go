package legacyreader_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestDependencyBoundaries(t *testing.T) {
	const core = "github.com/icansemiz/laravel-go-importer"
	const contract = core + "/reader"
	const example = "example.com/legacyreader"

	// Inspect production imports separately from the Laravel application in the tests.
	dependencies := func(pkg string) []string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", "list", "-mod=readonly", "-deps",
			"-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", pkg)
		cmd.Env = append(os.Environ(), "GOWORK=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list %s: %v\n%s", pkg, err, out)
		}
		return strings.Fields(string(out))
	}

	for _, dep := range dependencies(contract) {
		if dep != contract {
			t.Errorf("the reader contract pulls in %s", dep)
		}
	}
	for _, dep := range dependencies(example) {
		if dep != example && dep != contract {
			t.Errorf("the example reader pulls in %s", dep)
		}
	}
	for _, dep := range dependencies(core) {
		if dep == "go.laravel.com/db/mysql" || dep == "go.laravel.com/db/postgres" {
			t.Errorf("the importer pulls in a server driver: %s", dep)
		}
		if dep == example || strings.HasPrefix(dep, contract+"/") {
			t.Errorf("the importer pulls in a concrete reader or test helper: %s", dep)
		}
	}
}
