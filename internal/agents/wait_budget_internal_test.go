package agents

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

func TestWaitBudgetWithFacts(t *testing.T) {
	t.Parallel()
	fact := compaction.Outcome{CallID: "build", JobID: "id", Command: "go test", Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", 910)}
	for _, message := range []string{strings.Repeat("x", 32800) + strings.Repeat("\n", 3200), strings.Repeat("\"\\\n<&界", 22000), strings.Repeat("界", 36000)} {
		statuses := map[string]Status{"child": {State: engine.AgentCompleted, Message: message, outcomes: []compaction.Outcome{fact}}}
		got := newWaitResult(statuses, false)
		b, err := json.Marshal(got)
		require.NoError(t, err)
		assert.True(t, json.Valid(b))
		assert.LessOrEqual(t, utf8.RuneCount(b), operation.DefaultMaxOutputLength)
		_, truncated := operation.BoundOutput(string(b), operation.DefaultMaxOutputLength)
		assert.False(t, truncated)
		assert.Equal(t, []compaction.Outcome{fact}, got.Facts["child"])
		assert.NotEmpty(t, got.Status["child"].Message)
		assert.Equal(t, message, statuses["child"].Message, "the waiting child's copy must be untouched")
	}
	oversized := newWaitResult(map[string]Status{strings.Repeat("\\", 40001): {State: engine.AgentNotFound}}, false)
	assert.Empty(t, oversized.Status)
	assert.Contains(t, oversized.Note, "fewer")
}
