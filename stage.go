package importer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"go.laravel.com/date"

	"github.com/icansemiz/laravel-go-importer/internal/store"
	"github.com/icansemiz/laravel-go-importer/reader"
)

const pageSize = 500

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func newID() string {
	var token [16]byte
	rand.Read(token[:])
	return hex.EncodeToString(token[:])
}

func scopeHash(scope string) (string, error) {
	if strings.TrimSpace(scope) == "" || len(scope) > 255 || !utf8.ValidString(scope) {
		return "", errors.New("importer: specify a valid scope of up to 255 bytes")
	}
	return digest([]byte(scope)), nil
}

// Stage consumes and closes src. All input fields and positions become
// available together after a clean end of input. The caller authorizes scope.
func Stage(ctx context.Context, scope string, src reader.Reader) (*Run, error) {
	if src == nil {
		return nil, errors.New("importer: missing reader")
	}
	hash, err := scopeHash(scope)
	if err != nil {
		return nil, closeReader(src, err)
	}
	run := &Run{app: From(ctx), id: newID(), scope: hash}
	meta := store.Run{
		ID: run.id, ScopeHash: hash, BindingHash: rawBinding,
		ExpiresNS: date.Now(ctx).Add(run.app.retention).UnixNano(),
	}
	if err := store.Start(ctx, meta, store.Raw); err != nil {
		return nil, closeReader(src, err)
	}
	if err := run.capture(ctx, src, &meta); err != nil {
		return nil, errors.Join(err, store.Discard(ctx, run.id))
	}
	return run, nil
}

func (r *Run) capture(ctx context.Context, src reader.Reader, meta *store.Run) error {
	hash := sha256.New()
	buf := make([]store.Row, 0, pageSize)
	err := r.app.Read(ctx, src, func(row reader.Record) error {
		data, err := encodeSource(row)
		if err != nil {
			return err
		}
		hash.Write(data)
		hash.Write([]byte{'\n'})
		buf = append(buf, store.Row{RecordNo: row.Position.Number, Payload: string(data)})
		meta.ReadCount++
		if len(buf) < cap(buf) {
			return nil
		}
		if err := store.Insert(ctx, r.id, store.Raw, buf); err != nil {
			return err
		}
		clear(buf)
		buf = buf[:0]
		return nil
	})
	if err != nil {
		return err
	}
	if err := store.Insert(ctx, r.id, store.Raw, buf); err != nil {
		return err
	}
	meta.SourceHash = hex.EncodeToString(hash.Sum(nil))
	meta.ExpiresNS = date.Now(ctx).Add(r.app.retention).UnixNano()
	return store.Publish(ctx, *meta, store.Raw)
}

func encodeSource(row reader.Record) ([]byte, error) {
	// Reject malformed strings before JSON encoding can silently replace bytes.
	if !utf8.ValidString(row.Position.Path) {
		return nil, errors.New("importer: invalid source path")
	}
	for key, value := range row.Fields {
		if !utf8.ValidString(key) || !utf8.ValidString(value.Raw) || value.Kind > reader.Null {
			return nil, errors.New("importer: invalid source field")
		}
	}
	return json.Marshal(row)
}
