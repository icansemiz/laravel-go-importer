package importer

import (
	"context"
	"fmt"

	"go.laravel.com/console"

	"github.com/icansemiz/laravel-go-importer/internal/store"
)

// Prune removes expired previews and their reports across all scopes.
// Use it only from an authorized application maintenance task.
func Prune(ctx context.Context) (int, error) { return store.Prune(ctx) }

type pruneCommand struct{}

func (pruneCommand) Name() string        { return "importer:prune" }
func (pruneCommand) Description() string { return "Remove expired import previews and reports" }
func (pruneCommand) Run(ctx context.Context, c *console.Console) error {
	n, err := Prune(ctx)
	if err == nil {
		c.Line(fmt.Sprintf("Removed %d expired import runs.", n))
	}
	return err
}
