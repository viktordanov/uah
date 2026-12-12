package agents

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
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

func TestWaitSharesFactCapacity(t *testing.T) {
	t.Parallel()
	fact := func(id string, tail int) compaction.Outcome {
		return compaction.Outcome{CallID: id, JobID: id, Command: "go test", Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", tail)}
	}
	first := []compaction.Outcome{fact("a", 600), fact("b", 750)}
	second := []compaction.Outcome{fact("c", 100)}
	statuses := map[string]Status{
		"worker":  {State: engine.AgentCompleted, outcomes: first},
		"other":   {State: engine.AgentErrored, outcomes: second},
		"done":    {State: engine.AgentCompleted},
		"missing": {State: engine.AgentNotFound},
		"unknown": {State: engine.AgentNotFound},
	}
	got := newWaitResult(statuses, false)
	assert.Equal(t, first, got.Facts["worker"], "redistribute remaining capacity to complete entries")
	assert.Equal(t, second, got.Facts["other"])
	assert.Empty(t, got.Note)
}

func TestWaitRetriesChildFacts(t *testing.T) {
	t.Parallel()
	makeChild := func(id string) *child {
		facts := []compaction.Outcome{{CallID: id, JobID: id, Command: "go test", Directory: "/work", Exit: new(1), Tail: strings.Repeat("x", 1450)}}
		return &child{id: id, parent: "owner", gen: 1, notified: 1, s: &session.Session{}, status: Status{State: engine.AgentCompleted, Message: "done", outcomes: facts}}
	}
	m := &Manager{children: map[string]*child{"a": makeChild("a"), "b": makeChild("b")}}
	wait := func(ids ...string) waitResult {
		statuses, timeout, err := m.wait(t.Context(), "owner", ids, time.Second)
		require.NoError(t, err)
		return newWaitResult(statuses, timeout)
	}
	got := wait("b", strings.Repeat("\\", 40001))
	require.Contains(t, got.Note, "fewer")
	require.Empty(t, got.Status)
	require.Len(t, wait("b").Facts["b"], 1, "complete retry after oversized result")
	got = wait("b", "a")
	require.Contains(t, got.Note, "fewer")
	require.Len(t, got.Facts, 1)
	require.Len(t, got.Facts["a"], 1, "stable order")
	require.Equal(t, m.children["b"].status.outcomes, wait("b").Facts["b"], "retry after partial result")
	require.Equal(t, m.children["a"].status.outcomes, wait("a").Facts["a"])
	m.children["a"].told = 1
	assert.Empty(t, wait("a").Facts, "a confirmed notification already contained the facts")
}
