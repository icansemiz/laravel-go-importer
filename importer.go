// Package importer provides record streaming for Laravel for Go applications.
// Install New() in laravel.Options.Packages and resolve the service with From.
package importer

import (
	"context"
	"errors"
	"fmt"
	"io"

	laravel "go.laravel.com"

	"github.com/icansemiz/laravel-go-importer/reader"
)

// Config controls the importer installed in one Laravel application.
type Config struct {
	// MaxRecords limits the records delivered per read. Zero disables the limit.
	MaxRecords int
}

type provider struct {
	configure []func(*Config)
}

// New installs the importer. Callbacks run after Laravel reads IMPORTER_MAX_RECORDS.
func New(configure ...func(*Config)) laravel.Package {
	return provider{configure: configure}
}

func (p provider) Register(app *laravel.Registrar) error {
	cfg := Config{MaxRecords: app.Env().Int("IMPORTER_MAX_RECORDS", 0)}
	for _, configure := range p.configure {
		configure(&cfg)
	}
	if cfg.MaxRecords < 0 {
		return errors.New("importer: IMPORTER_MAX_RECORDS cannot be negative")
	}
	app.Services(&Importer{maxRecords: int64(cfg.MaxRecords)})
	return nil
}

// From returns the importer registered in the current request, command or job.
func From(ctx context.Context) *Importer {
	return laravel.ServicesOf[*Importer](ctx)
}

// Importer holds application settings. Each Read uses its own reader and counter.
type Importer struct {
	maxRecords int64
}

// ErrRecordLimit means the source contains more records than the application allows.
var ErrRecordLimit = errors.New("importer: record limit exceeded")

// Read visits each record in order and closes src exactly once, including on error.
// It returns both processing and close errors. A later error cannot undo earlier
// calls to visit. Keep database writes out of this callback when staging an import.
func (im *Importer) Read(ctx context.Context, src reader.Reader, visit func(reader.Record) error) (err error) {
	if src == nil {
		return errors.New("importer: missing reader")
	}
	defer func() { err = closeReader(src, err) }()
	if visit == nil {
		return errors.New("importer: missing visitor")
	}

	for number := int64(1); ; number++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		row, readErr := src.Next(ctx)
		if readErr == io.EOF {
			if row.Position != (reader.Position{}) || row.Fields != nil {
				return errors.New("importer: reader returned a record with EOF")
			}
			return ctx.Err()
		}
		if readErr != nil {
			return fmt.Errorf("importer: read record %d: %w", number, readErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if im.maxRecords > 0 && number > im.maxRecords {
			return fmt.Errorf("%w (%d)", ErrRecordLimit, im.maxRecords)
		}
		if row.Position.Number != number {
			return fmt.Errorf("importer: expected record %d, got %d", number, row.Position.Number)
		}
		if err := visit(row); err != nil {
			return fmt.Errorf("importer: visit record %d: %w", number, err)
		}
	}
}

func closeReader(src reader.Reader, err error) error {
	if closeErr := src.Close(); closeErr != nil {
		return errors.Join(err, fmt.Errorf("importer: close reader: %w", closeErr))
	}
	return err
}
