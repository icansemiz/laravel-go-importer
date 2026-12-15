package readertest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"

	"github.com/icansemiz/laravel-go-importer/reader"
)

// Check reads a small fixture from src and closes it even on failure.
// It checks one-based numbering, source locations, field values and clean EOF.
// The order of want determines the expected record numbers. Check retains the
// returned records to detect readers that overwrite previously returned fields.
func Check(ctx context.Context, src reader.Reader, want ...reader.Record) (err error) {
	defer func() {
		if closeErr := src.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close reader: %w", closeErr))
		}
	}()

	got := make([]reader.Record, len(want))
	for i, expected := range want {
		row, err := src.Next(ctx)
		if err != nil {
			return fmt.Errorf("read record %d: %w", i+1, err)
		}
		expected.Position.Number = int64(i + 1)
		if row.Position != expected.Position {
			return fmt.Errorf("record %d: got position %+v, want %+v", i+1, row.Position, expected.Position)
		}
		if !maps.Equal(row.Fields, expected.Fields) {
			return fmt.Errorf("record %d: fields differ from fixture", i+1)
		}
		got[i] = row
	}

	end, err := src.Next(ctx)
	if err == nil {
		return fmt.Errorf("unexpected record after %d records", len(want))
	}
	if err != io.EOF {
		return fmt.Errorf("after %d records: %w", len(want), err)
	}
	if end.Position != (reader.Position{}) || end.Fields != nil {
		return errors.New("reader returned a record with EOF")
	}
	for i, row := range got {
		if !maps.Equal(row.Fields, want[i].Fields) {
			return fmt.Errorf("record %d: fields changed after a later read", i+1)
		}
	}
	return nil
}
