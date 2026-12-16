package csv

import (
	"bufio"
	"context"
	"io"
)

// input limits raw bytes before encoding/csv can grow its buffers for a
// long physical line or an unterminated quoted field spanning many lines.
type input struct {
	src           io.Reader
	ctx           context.Context
	total, record int64
}

func (s *input) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	left := min(s.total, s.record)
	if left <= 0 {
		// At an exact boundary only one more byte can distinguish EOF from truncation.
		n, err := s.src.Read(p[:1])
		if n == 0 {
			return 0, err
		}
		if s.total == 0 {
			return 0, ErrInputTooLarge
		}
		return 0, ErrRecordTooLarge
	}
	n, err := s.src.Read(p[:min(left, int64(len(p)))])
	s.total -= int64(n)
	s.record -= int64(n)
	return n, err
}

// Look for a BOM before CSV parsing so that a quoted first header works.
// A short header on a pipe should not have to wait for the first data row.
func (s *input) skipBOM(buf *bufio.Reader) error {
	s.record = 1
	first, err := buf.Peek(1)
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return err
	}
	if first[0] != 0xef {
		return nil
	}
	s.record = 2
	prefix, err := buf.Peek(3)
	if err != nil && err != io.EOF {
		return err
	}
	if string(prefix) == "\uFEFF" {
		buf.Discard(3)
	}
	return nil
}
