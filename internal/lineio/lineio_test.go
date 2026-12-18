package lineio_test

import (
	"bufio"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/lineio"
)

func TestBorrowLine(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 40)
	br := bufio.NewReaderSize(strings.NewReader("short\n"+long+"\nlast"), 16)
	var got []string
	for {
		line, err := lineio.BorrowLine(br)
		got = append(got, string(line)) // copy before the next read
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
	}
	require.Equal(t, []string{"short\n", long + "\n", "last"}, got)
}
