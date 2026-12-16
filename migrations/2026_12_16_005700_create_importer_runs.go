package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createRuns(ctx context.Context) error {
	return schema.Create(ctx, "importer_runs", func(t *schema.Blueprint) {
		t.String("run_id").Length(32).Primary()
		t.String("scope_hash").Length(64)
		t.String("binding_hash").Length(64)
		t.String("source_hash").Length(64).Default("")
		t.String("profile_name")
		t.String("profile_version")
		t.String("target_name")
		t.String("state").Length(16)
		for _, name := range []string{"read_count", "new_count", "changed_count", "unchanged_count", "rejected_count", "written", "last_record", "failed_batch"} {
			t.BigInteger(name).Default(0)
		}
		t.BigInteger("updated_ns")
		t.BigInteger("expires_ns")
		t.Index("state", "expires_ns")
	})
}
