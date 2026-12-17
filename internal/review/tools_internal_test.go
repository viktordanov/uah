package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
	require.NotNil(t, ev)
	require.Equal(t, FileEvidence{Path: "/ws/task.sh", Resolved: "/real/task.sh", Hash: hex.EncodeToString(sum[:])}, FileEvidence{Path: ev.Path, Resolved: ev.Resolved, Hash: ev.Hash}, "a range still pins the whole file")
	require.True(t, ev.Partial, "but it did not show the file")

	text, ev = readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"big"}`}, DefaultLimits)
	require.NotNil(t, ev)
	require.True(t, covered([]FileEvidence{*ev})[0].Partial, "a file over the reader's cap is never read in full")
	require.Contains(t, text, "deny an action that depends on it")

	_, ev = readCall(t.Context(), read, llm.ToolCall{Arguments: `{"path":"gone"}`}, DefaultLimits)
	require.Nil(t, ev)

	item, ev := runCall(t.Context(), nil, nil, llm.ToolCall{Name: "read_file", Arguments: `{"path":"task.sh"}`}, DefaultLimits)
	require.Nil(t, ev, "no reader, no read_file")
	require.Contains(t, item.Data.(llm.ToolResult).Output[0].Value, "unsupported call")
}

// TestReadCallPartial: a read the output budget cut shows none of its
// range in full, so a file, also one of many short lines, is partial until
// reads that were not cut cover every line.
func TestReadCallPartial(t *testing.T) {
	content := "short\n" + strings.Repeat("x", 64) + "\n"
	read := func(_ context.Context, path string) (string, string, []byte, error) {
		return path, path, []byte(content), nil
	}
	call := func(args string) FileEvidence {
		_, ev := readCall(t.Context(), read, llm.ToolCall{Arguments: args}, Limits{OutputBytes: 32})
		require.NotNil(t, ev)

		return *ev
	}
	require.True(t, call(`{"path":"a"}`).Partial, "a line longer than the budget")
	require.True(t, call(`{"path":"a","limit":1}`).Partial, "a range is not the file")

	content = strings.Repeat("line of the script\n", 10) // 190 bytes, short lines
	whole := call(`{"path":"a"}`)
	require.True(t, whole.Partial, "middle-truncated")
	pages := []FileEvidence{whole, call(`{"path":"a","limit":1}`), call(`{"path":"a","offset":2,"limit":1}`)}
	require.True(t, covered(pages)[0].Partial, "lines 3-10 unseen")
	for i := 3; i <= 10; i++ {
		pages = append(pages, call(fmt.Sprintf(`{"path":"a","offset":%d,"limit":1}`, i)))
	}
	for _, f := range covered(pages) {
		require.False(t, f.Partial, "paged through")
	}
	require.Len(t, distinct(covered(pages)), 1, "one check per path and content")
	changed := call(`{"path":"a"}`)
	changed.Hash = "other"
	require.True(t, covered(append(pages, changed))[len(pages)].Partial, "pages of other content do not count")

	content = "short\n"
	require.False(t, call(`{"path":"a"}`).Partial)
}
