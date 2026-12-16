package session

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplayBorrowedLines(t *testing.T) {
	line := func(id int, text string) string {
		return fmt.Sprintf(`{"Sequence":%d,"RecordedAt":"2026-10-17T10:00:00Z","Kind":"input","Data":{"ID":"m%d","Kind":"external","Payload":%q}}`, id, id, text)
	}
	// A code point straddles the buffer boundary. The last line has no newline.
	first := line(1, "first") + "\n"
	padding := replayBufferSize - len(first) - strings.Index(line(2, "padding"), "padding") - 1
	large := strings.Repeat("x", padding) + "λ" + strings.Repeat("y", 1<<20)
	src := first + line(2, large) + "\n" + line(3, "last")
	br := bufio.NewReaderSize(strings.NewReader(src), replayBufferSize)
	events, err := decodeEvents(t.Context(), br)
	require.NoError(t, err)

	// A converted session uses the same buffer for the next run too.
	dir := t.TempDir()
	sessionFile(t, dir, "import", "msg", "msg")
	prior := withPrior(t.Context(), br, dir, "import", nil)
	require.Len(t, prior, 1)
	br.Reset(bytes.NewReader(bytes.Repeat([]byte("z"), replayBufferSize)))
	_, err = br.Peek(replayBufferSize)
	require.NoError(t, err)
	require.Equal(t, []string{"first", large, "last"}, messages(LoadedRun{Events: events}))
	require.Equal(t, []string{"message 1", "message 2"}, messages(prior[0]))
}

func TestCancelReplayDuringLargeEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	trigger := &cancelReplay{ctx, cancel, 3}
	src := bytes.NewReader(bytes.Repeat([]byte("x"), 1<<20))
	br := bufio.NewReaderSize(replayReader{trigger, src}, replayBufferSize)
	events, err := decodeEvents(trigger, br)
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, events)
	require.Positive(t, src.Len(), "leave unread data on disk after cancellation")
}
