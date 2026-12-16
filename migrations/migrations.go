// Package migrations contains the forward migrations registered by importer.New.
package migrations

import "go.laravel.com/db"

// All installs the run metadata before its staging and report rows.
var All = []db.Migration{
	{Name: "2026_12_16_005700_create_importer_runs", Run: createRuns},
	{Name: "2026_12_16_005701_create_importer_rows", Run: createRows},
	{Name: "2026_12_16_130000_stage_raw_records", Run: stageRawRecords},
}
