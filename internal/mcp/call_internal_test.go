package mcp

import (
	"fmt"
	"log/slog"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// The close can surface in the call before the watcher sees it. A reply
// lost after a write is indistinguishable from a pre-send close in v1.9.
func TestLostReplyNeverReplaysAndRetiresSession(t *testing.T) {
	t.Parallel()
	m := &Manager{ctx: t.Context(), opts: Options{Logger: slog.New(slog.DiscardHandler)}}
	s := &server{
		name: "test", state: StateReady, session: &sdk.ClientSession{},
		readyAt: time.Now(), restarts: MaxRestarts,
	}
	calls := 0
	send := func(*sdk.ClientSession) error {
		calls++

		return fmt.Errorf("%w: calling tools/call: EOF", sdk.ErrConnectionClosed)
	}
	require.ErrorIs(t, m.send(t.Context(), s, send), sdk.ErrConnectionClosed)
	require.ErrorIs(t, m.send(t.Context(), s, send), errUnavailable)
	require.Equal(t, 1, calls)
	require.Equal(t, StateFailed, s.state)
}
