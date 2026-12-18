// Package lineio reads newline-terminated records without copying each one.
package lineio

import (
	"bufio"
	"errors"
)

// BorrowLine returns the next line, including its '\n'. Unlike
// bufio.Reader.ReadLine, it keeps the newline and joins a line longer than
// the buffer. The returned slice usually points into br's buffer: it stays
// valid only until the next read from br, so decode or copy it first.
// Only a line longer than the buffer is copied.
func BorrowLine(br *bufio.Reader) ([]byte, error) {
	line, err := br.ReadSlice('\n')
	if !errors.Is(err, bufio.ErrBufferFull) {
		return line, err
	}
	var record []byte
	for errors.Is(err, bufio.ErrBufferFull) {
		record = append(record, line...)
		line, err = br.ReadSlice('\n')
	}

	return append(record, line...), err
}
