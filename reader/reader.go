// Package reader defines the record stream shared by import sources.
package reader

import "context"

// Reader supplies one logical record at a time. Use it from a single goroutine.
type Reader interface {
	// Next returns an independent record that remains valid after later reads.
	// It reports a canceled context before consuming another record.
	// A clean end returns Record{} and io.EOF. Any other error stops the import.
	Next(context.Context) (Record, error)

	// Close releases resources owned by the reader. The consumer calls Close
	// once, including on early exit. The caller retains ownership of its input.
	Close() error
}

// Record holds source fields before mapping, validation or type conversion.
// A missing key differs from an explicit Null or an empty Text value.
type Record struct {
	Position Position
	Fields   map[string]Value
}

// Position identifies a record independently of the source format.
type Position struct {
	Number int64  // Sequential record number starting at one, excluding headers.
	Line   int64  // First physical line, starting at one, or zero when unknown.
	Path   string // Optional source location, such as a sheet name or JSON path.
}

// Value preserves the source representation without rounding numbers or
// stripping leading zeros. The zero value represents empty text.
type Value struct {
	Kind Kind
	Raw  string
}

// Kind identifies the source type of a field.
type Kind uint8

const (
	Text    Kind = iota
	Number       // Raw contains the original numeric token.
	Boolean      // Raw is "true" or "false".
	Null         // Raw is empty.
)
