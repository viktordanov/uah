package embedded

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/images"
)

func pasted(t *testing.T, text string, refs ...string) llm.Item {
	t.Helper()
	imgs := make([]images.Image, 0, len(refs))
	for n, ref := range refs {
		imgs = append(imgs, images.Image{Label: images.Label(n + 1), Ref: ref, Width: 1, Height: 1})
	}

	return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: images.Join(text, imgs)}}
}

func plain(role llm.Role, text string) llm.Item {
	return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
}

// imageCalls are the request's ViewImage call IDs, in order, each checked to be
// followed by its own result.
func imageCalls(t *testing.T, req llm.Request) []string {
	t.Helper()
	var ids []string
	for i, item := range req.Input {
		call, ok := item.Data.(llm.ToolCall)
		if !ok || call.Name != tool.ViewImageName {
			continue
		}
		require.Less(t, i+1, len(req.Input))
		result, ok := req.Input[i+1].Data.(llm.ToolResult)
		require.True(t, ok, "a result follows the call")
		require.Equal(t, call.CallID, result.CallID)
		ids = append(ids, call.CallID)
	}

	return ids
}

func noData(string) (string, error) { return "data:image/png;base64,AA==", nil }

var (
	refA = strings.Repeat("a", 64) + ".png"
	refB = strings.Repeat("b", 64) + ".png"
)

// TestWithImages_IDsSurviveRemovedItems (B6): a compaction or an elision
// removes items before a message with a pasted image; its call keeps its ID,
// so the request's prefix from that message on stays the same.
func TestWithImages_IDsSurviveRemovedItems(t *testing.T) {
	t.Parallel()

	history := []llm.Item{
		plain(llm.RoleUser, "first"),
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "call-1", Name: "Bash", Arguments: `{"command":"ls"}`}},
		{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "call-1", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "a.go"}}}},
		plain(llm.RoleAssistant, "one file"),
		pasted(t, "what is [Image #1]?", refA),
		plain(llm.RoleAssistant, "a square"),
	}
	before := withImages(llm.Request{Input: history}, noData)
	compacted := withImages(llm.Request{Input: append([]llm.Item{history[0]}, history[4:]...)}, noData)
	elided := withImages(llm.Request{Input: history[3:]}, noData)

	ids := imageCalls(t, before)
	require.Len(t, ids, 1)
	assert.Regexp(t, regexp.MustCompile(`^uah_image_[0-9a-f]{20}$`), ids[0])
	assert.Equal(t, ids, imageCalls(t, compacted), "the same image keeps its ID after a compaction")
	assert.Equal(t, ids, imageCalls(t, elided), "and after an elision")
	assert.Equal(t, before.Input[4:], compacted.Input[1:], "the request from the message on is the same")
}

// TestWithImages_IDsAreUnique: the same image pasted twice in one message,
// in two messages, and in two identical messages gets a new ID each time,
// and dropping the first message keeps the second's ID.
func TestWithImages_IDsAreUnique(t *testing.T) {
	t.Parallel()

	history := []llm.Item{
		pasted(t, "compare [Image #1] and [Image #2]", refA, refA),
		pasted(t, "and [Image #1]?", refA),
		pasted(t, "again [Image #1]", refB),
		pasted(t, "again [Image #1]", refB),
		pasted(t, "[Image #1] [Image #2]", refA, refB),
	}
	ids := imageCalls(t, withImages(llm.Request{Input: history}, noData))
	require.Len(t, ids, 7)
	unique := map[string]bool{}
	for _, id := range ids {
		unique[id] = true
	}
	assert.Len(t, unique, 7, "every call has its own ID: %v", ids)

	assert.Equal(t, ids[2:], imageCalls(t, withImages(llm.Request{Input: history[1:]}, noData)),
		"another message pasting the same image keeps its ID when the first is gone")
	assert.Equal(t, ids[3:], imageCalls(t, withImages(llm.Request{Input: history[2:]}, noData)))
}
