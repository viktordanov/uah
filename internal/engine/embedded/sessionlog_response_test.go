package embedded

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

// A pipe accepts the small response record but cannot fsync it. Hooks
// can cause external effects as soon as the first observer is notified.
func TestLogStoreBlocksToolObserversOnResponseSyncFailure(t *testing.T) {
	t.Parallel()

	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reader.Close()
	log := newLogStore(nil, writer.Name(), "s")
	log.f = writer
	defer log.Close()
	log.head = newLogHead(nil)
	log.head.turns["t"] = true
	observed := false
	log.AddObserver(func(session.ID, sessionstore.Item) { observed = true })
	call := llm.ToolCall{CallID: "call", Name: "Bash", Arguments: "{}"}
	err = log.AppendModelResponse(t.Context(), "s", sessionstore.ModelResponse{
		TurnID:   "t",
		Response: llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: call}}},
	})
	require.Positive(t, log.size, "the write itself succeeded")
	require.ErrorContains(t, err, "failed to sync the session file")
	require.False(t, observed)
	// A second caller that captured this offset before the failure must
	// return the original error without retrying the failed sync.
	require.Same(t, err, log.syncThrough(writer, log.size, false))
}

// With PreToolUse hooks, a response with calls is flushed from the drive's
// cache before the observers start them; without calls, or without hooks,
// a sync suffices.
func TestLogStoreFlushesResponsesWithCallsForHooks(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		hooks, call bool
		flushed     bool
	}{
		{name: "hooks and a call", hooks: true, call: true, flushed: true},
		{name: "hooks, no call", hooks: true},
		{name: "a call, no hooks", call: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "log")
			require.NoError(t, err)
			log := newLogStore(nil, f.Name(), "s")
			log.f, log.flushCalls = f, tc.hooks
			defer log.Close()
			log.head = newLogHead(nil)
			log.head.turns["t"] = true
			var flushedAtObserver, syncedAtObserver int64
			log.AddObserver(func(session.ID, sessionstore.Item) { flushedAtObserver, syncedAtObserver = log.flushed, log.synced })
			out := []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleAssistant}}}
			if tc.call {
				out = append(out, llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "call", Name: "Bash", Arguments: "{}"}})
			}
			require.NoError(t, log.AppendModelResponse(t.Context(), "s", sessionstore.ModelResponse{TurnID: "t", Response: llm.Response{Output: out}}))
			require.Equal(t, log.size, syncedAtObserver, "synced before the observers")
			if tc.flushed {
				require.Equal(t, log.size, flushedAtObserver)
			} else {
				require.Zero(t, flushedAtObserver)
			}
		})
	}
}
