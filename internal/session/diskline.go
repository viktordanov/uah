package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
)

var errDiskLine = errors.New("invalid or uncommitted transcript line")

// The streaming JSON decoder skips unknown values one token at a time,
// but even SkipValue buffers a whole string or number. Shorten those
// scalars before decoding. Leave structure, names and the short metadata
// strings to encoding/json, regardless of field order.
type diskLineReader struct {
	ctx          context.Context
	src          *io.SectionReader
	remaining    int64
	buf, pending []byte
	failure      error
	document     bool // sidecars can span lines and need no final newline

	fragment                []byte
	escaped, clipped, space bool
	digits                  int
}

func (r *diskLineReader) Read(p []byte) (int, error) {
	for len(r.pending) == 0 {
		if err := r.ctx.Err(); err != nil {
			r.failure = err

			return 0, err
		}
		if r.remaining == 0 {
			return 0, io.EOF
		}
		n, err := r.src.Read(r.buf)
		if err != nil && !errors.Is(err, io.EOF) {
			r.failure = err

			return 0, err
		}
		if n == 0 {
			return 0, io.ErrUnexpectedEOF
		}
		r.remaining -= int64(n)
		// The file may have been truncated since the reverse scan.
		// Require the very same line boundary before trusting the fields.
		if !r.document && r.remaining == 0 {
			if r.buf[n-1] != '\n' {
				return 0, errDiskLine
			}
			n--
		}
		if !r.document && bytes.IndexByte(r.buf[:n], '\n') >= 0 {
			return 0, errDiskLine
		}
		r.pending, err = r.shorten(r.buf[:n])
		if err != nil {
			return 0, err
		}
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]

	return n, nil
}

// Reuse the read buffer. Two digits preserve the invalid-leading-zero
// case, and one space still separates adjacent values.
func (r *diskLineReader) shorten(b []byte) ([]byte, error) {
	out := b[:0]
	for _, c := range b {
		if len(r.fragment) > 0 {
			keep, err := r.stringByte(c)
			if err != nil {
				return nil, err
			}
			if keep {
				out = append(out, c)
			}

			continue
		}
		if c >= '0' && c <= '9' {
			if r.digits == 2 {
				continue
			}
			r.digits++
		} else {
			r.digits = 0
		}
		space := c == ' ' || c == '\t' || c == '\r' || c == '\n'
		if space && r.space {
			continue
		}
		r.space = space
		if c == '"' {
			r.fragment = append(r.fragment, c)
		}
		out = append(out, c)
	}

	return out, nil
}

// Validate even discarded text in independently quoted pieces. A final
// escape may need up to six bytes (\uXXXX) before a piece can end. Long
// names retain a full first piece so they cannot become a metadata key.
func (r *diskLineReader) stringByte(c byte) (bool, error) {
	const chunk = 4096
	if c == '"' && !r.escaped {
		if r.clipped && !json.Valid(append(r.fragment, c)) {
			return false, errDiskLine
		}
		r.fragment = r.fragment[:0]
		r.clipped = false

		return true, nil
	}
	keep := !r.clipped
	r.escaped = c == '\\' && !r.escaped
	r.fragment = append(r.fragment, c)
	if len(r.fragment) >= chunk {
		if json.Valid(append(r.fragment, '"')) {
			r.fragment = r.fragment[:1]
			r.clipped = true
		} else if len(r.fragment) >= chunk+6 {
			return false, errDiskLine
		}
	}

	return keep, nil
}
