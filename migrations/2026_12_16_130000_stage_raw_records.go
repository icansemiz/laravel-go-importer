package migrations

import (
	"context"
	"go.laravel.com/schema"
)

func stageRawRecords(ctx context.Context) error {
	if err := schema.Alter(ctx, "importer_rows", func(t *schema.Blueprint) {
		t.DropIndex("importer_rows_identity")
		t.Integer("is_duplicate").Default(0)
		t.Integer("has_errors").Default(0)
	}); err != nil {
		return err
	}
	return schema.Alter(ctx, "importer_runs", func(t *schema.Blueprint) {
		t.String("source_id").Length(32).Default("")
		t.BigInteger("duplicate_count").Default(0)
	})
}
