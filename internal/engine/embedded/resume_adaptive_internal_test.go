package embedded

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// EffortUpdate sees the builder's input before the compactor rewrites
// it. A summary is not a user steer, nor is it a model response.
func TestCheckpointRoutesTheNextToolTurnLikeFullReplay(t *testing.T) {
	t.Parallel()
	msg := func(role llm.Role) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: "text"}}
	}
	system, user := msg(llm.RoleSystem), msg(llm.RoleUser)
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "c", Name: "Bash", Arguments: "{}"}}
	result := llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{CallID: "c", Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "done"}}}}
	update := llm.Item{Type: llm.ItemConfigurationUpdate, Data: llm.ConfigurationUpdate{ReasoningEffort: "high"}}
	route := func(input []llm.Item, prefix *resumeData) effortChoice {
		sw := switcher{adaptive: adaptiveRouter{steps: 1}, base: "high", updates: func(string) bool { return true }}
		if prefix != nil {
			sw.adaptive.restoreRouting(prefix)
		}
		sw.effortUpdate(llm.Request{Input: input, Model: llm.Model{ID: "test", ReasoningEffort: "high"}})
		require.NotNil(t, sw.update)

		return *sw.update
	}
	for _, covered := range [][]llm.Item{
		{user, update, call}, {user, call, result}, {user, call, result, user}, {user}, {user, call, result, msg(llm.RoleAssistant)},
	} {
		raw := slices.Concat([]llm.Item{system}, covered)
		rec, err := compaction.NewRecordCovering(raw, len(covered), "summary", compaction.TriggerManual, "test", time.Now())
		require.NoError(t, err)
		data, err := prepareResume(&coordinator.Recovery{Input: covered}, rec, nil)
		require.NoError(t, err)
		projected := slices.Concat([]llm.Item{system}, data.Recovery.Input)
		for _, tail := range [][]llm.Item{{result}, {result, user}, {msg(llm.RoleDeveloper)}, {user, call, result}, {call, result, update}, nil} {
			want := route(slices.Concat(raw, tail), nil)
			got := route(slices.Concat(projected, tail), &data)
			require.Equal(t, want, got, "covered=%v tail=%v", covered, tail)
		}
	}
}
