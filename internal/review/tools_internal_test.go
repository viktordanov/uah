package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/harness/llm"
)

// TestReadCall: read_file shows the requested lines and pins the whole
// file; a file it could not read pins nothing.
func TestReadCall(t *testing.T) {
	const content = "one\ntwo\nthree\n"
	read := func(_ context.Context, path string) (string, string, []byte, error) {
		switch path {
		case "big":
			return "", "", nil, ErrFileTooLarge
		case "gone":
			return "", "", nil, context.Canceled
		}

		return "/ws/" + path, "/real/" + path, []byte(content), nil
	}
	sum := sha256.Sum256([]byte(content))

	text, ev := readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"task.sh","offset":2,"limit":1}`}, DefaultLimits)
	require.Equal(t, "File: /real/task.sh (3 lines, showing 2-2)\ntwo\n", text)
	require.Equal(t, &FileEvidence{Path: "/ws/task.sh", Resolved: "/real/task.sh", Hash: hex.EncodeToString(sum[:])}, ev, "a range still pins the whole file")

	text, ev = readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"big"}`}, DefaultLimits)
	require.Nil(t, ev)
	require.Contains(t, text, "deny an action that depends on it")

	_, ev = readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"gone"}`}, DefaultLimits)
	require.Nil(t, ev)

	item, ev := runCall(t.Context(), nil, nil, llm.ToolCall{Name: "read_file", Arguments: `{"path":"task.sh"}`}, DefaultLimits)
	require.Nil(t, ev, "no reader, no read_file")
	require.Contains(t, item.Data.(llm.ToolResult).Output[0].Value, "unsupported call")
}

// TestReadCallPartial: a line longer than the output budget, which no
// offset can page through, marks the read partial.
func TestReadCallPartial(t *testing.T) {
	read := func(_ context.Context, path string) (string, string, []byte, error) {
		return path, path, []byte("short\n" + strings.Repeat("x", 64) + "\n"), nil
	}
	_, ev := readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"a"}`}, Limits{OutputBytes: 32})
	require.NotNil(t, ev)
	require.True(t, ev.Partial)
	_, ev = readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"a","limit":1}`}, Limits{OutputBytes: 32})
	require.False(t, ev.Partial)
}
