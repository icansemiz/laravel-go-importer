package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createRows(ctx context.Context) error {
	return schema.Create(ctx, "importer_rows", func(t *schema.Blueprint) {
		t.String("run_id").Length(32)
		t.String("kind").Length(12)
		t.BigInteger("record_no")
		t.String("key_hash").Length(64)
		t.LongText("payload")
		t.Primary("run_id", "kind", "record_no")
		t.Foreign("run_id").References("importer_runs", "run_id").CascadeOnDelete()
		t.Index("run_id", "kind", "key_hash", "record_no").Name("importer_rows_identity")
	})
}
