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
