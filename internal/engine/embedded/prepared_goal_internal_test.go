package embedded

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/session"
)

func TestPreparedGoalSubmission(t *testing.T) {
	t.Parallel()
	const id = "uah-goal-turn-11223344-2222-4444-8888-0123456789ab"
	const record = "uah-goal-record-11223344-2222-4444-8888-0123456789ab"
	const task = "fix a&b/main.go"
	text := goal.Continuation(goal.Goal{Objective: task, MaxContinuations: 2, Continuations: 1})
	in := submittedInput(t, id, text)
	got, used := replaySubmission(in, len(task))
	require.Equal(t, task, got)
	require.Equal(t, len(task), used)
	_, used = replaySubmission(in, len(task)-1)
	require.Zero(t, used)
	turn := core.UserInput{ID: id, Text: text}
	require.Equal(t, []string{"a&b/main.go"}, taskPaths(turn))
	servers := []string{"the", "goal", "blocked"}
	require.Equal(t, requestWords(core.Request{Prompt: task}, servers), requestWords(core.Request{Messages: []core.UserInput{turn}}, servers))
	pasted := turn
	pasted.ID = "ordinary"
	require.Contains(t, taskPaths(pasted), "complete")
	require.Equal(t, text, session.TaskText(pasted.ID, text))
	var tr transcript
	require.Empty(t, users(said(&tr, userItem(text))), "the goal's continuation is uah's")
	for _, m := range []core.UserInput{
		{ID: record, Text: goal.UserSet("$triage @docs unrelated/main.go", goal.StatusPaused)},
		{ID: record, Text: goal.UserCleared()},
		{ID: session.NoDiscoveryPrefix + id, Text: text},
		{ID: id, Text: strings.Replace(text, "</objective>", "", 1)},
		{ID: id, Text: "$triage @docs unrelated/main.go"},
	} {
		require.Empty(t, taskPaths(m))
		require.False(t, mayNameSkill(m))
		got, used := replaySubmission(submittedInput(t, m.ID, m.Text), replayTaskBytes)
		require.Empty(t, got)
		require.Zero(t, used)
	}
	note := goal.UserSet("$triage @docs unrelated/main.go", goal.StatusPaused)
	entries := users(said(&tr, llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: note, Origin: session.OriginUser}}))
	require.Equal(t, []string{note}, entries, "the user's goal change, stamped")
	turn.Text = goal.Continuation(goal.Goal{Objective: "$triage @docs read api/main.go"})
	require.True(t, mayNameSkill(turn))
	require.Contains(t, taskPaths(turn), "api/main.go")
}
