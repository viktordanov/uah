package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// childAsked is a session whose subagent Rex, under Ada, asked the two
// questions while the main agent is idle.
func childAsked(t *testing.T) state.State {
	t.Helper()
	s, effects := apply(state.New(t0),
		session.SessionOpened{At: t0, ID: "s1", Settings: settings()},
		engine.AgentUpdated{At: t0, ID: "subagent-ada", Nickname: "Ada", State: engine.AgentRunning, Started: t0},
		session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: twoQuestions, AgentID: "subagent-ada", AgentPath: []string{"Ada", "Rex"}},
	)
	assert.Empty(t, effects, "nothing opens a view by itself")
	assert.Nil(t, s.View)

	return s
}

func lastText(s state.State) string { return s.Items[len(s.Items)-1].Text }

// TestSubagentQuestions_EscSkips: esc skips a subagent's questions, once,
// and never interrupts a run; the transcript says so.
func TestSubagentQuestions_EscSkips(t *testing.T) {
	s := childAsked(t)
	q := pending(t, s)
	assert.Equal(t, "Ada › Rex", q.Asker())

	s, effects := apply(s, state.QuestionDismiss{})
	assert.Equal(t, []state.Effect{state.EffSetDraft{}, state.EffSkipQuestions{ID: "q1"}}, effects)
	_, effects = apply(s, state.QuestionDismiss{}, state.QuestionAnswer{})
	assert.Empty(t, effects, "skipped once; a second esc does not reach any run")

	s, _ = apply(s, session.QuestionsAnswered{At: t0, ID: "q1", Skipped: true})
	_, ok := s.PendingQuestions()
	assert.False(t, ok)
	assert.Equal(t, "Ada › Rex asked: Migration, Rollout → skipped", lastText(s))
}

// TestSubagentQuestions_NoteFirst: esc while writing a note drops the
// note, as for the main agent's questions; the next esc skips.
func TestSubagentQuestions_NoteFirst(t *testing.T) {
	s, effects := apply(childAsked(t), state.QuestionNote{}, state.QuestionDismiss{})
	assert.Equal(t, []state.Effect{state.EffSetDraft{}, state.EffSetDraft{}}, effects)
	_, effects = apply(s, state.QuestionDismiss{})
	assert.Contains(t, effects, state.Effect(state.EffSkipQuestions{ID: "q1"}))
}

// TestSubagentQuestions_Answered: the answers go to the session as for the
// main agent's questions, and the transcript gets one line with the agent.
func TestSubagentQuestions_Answered(t *testing.T) {
	s, effects := apply(childAsked(t), state.QuestionPick{Number: 2}, state.QuestionPick{Number: 1})
	want := engine.Answers{"strategy": {Answers: []string{"Rename in place"}}, "rollout": {Answers: []string{"Next deploy"}}}
	assert.Contains(t, effects, state.Effect(state.EffAnswerQuestions{ID: "q1", Answers: want}))

	s, _ = apply(s, session.QuestionsAnswered{At: t0, ID: "q1", Answers: want})
	assert.Equal(t, "Ada › Rex asked: Migration → Rename in place; Rollout → Next deploy", lastText(s))

	s, _ = apply(s,
		session.QuestionsAsked{At: t0, ID: "q2", CallID: "c2", Questions: twoQuestions[:1], AgentID: "subagent-ada", AgentPath: []string{"Ada"}},
		session.QuestionsAnswered{At: t0, ID: "q2", Canceled: true},
	)
	assert.Equal(t, "Ada's question ended unanswered: Migration", lastText(s))
}

// TestSubagentQuestions_HeaderWithColon: the transcript's line keeps a
// header that holds ": " whole, apart from the answer.
func TestSubagentQuestions_HeaderWithColon(t *testing.T) {
	question := engine.Question{ID: "db", Header: "DB: target", Question: "Which database?", Options: []engine.QuestionOption{{Label: "SQLite"}, {Label: "Postgres"}}}
	answers := engine.Answers{"db": {Answers: []string{"SQLite"}}}
	s, _ := apply(state.New(t0),
		session.SessionOpened{At: t0, ID: "s1", Settings: settings()},
		session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: []engine.Question{question}, AgentID: "subagent-ada", AgentPath: []string{"Ada"}},
		session.QuestionsAnswered{At: t0, ID: "q1", Answers: answers},
	)
	assert.Equal(t, "Ada asked: DB: target → SQLite", lastText(s))
}

// TestSubagentQuestions_Queue: approvals show first, then the questions in
// the order they came, the main agent's and each subagent's.
func TestSubagentQuestions_Queue(t *testing.T) {
	s, _ := apply(childAsked(t),
		session.QuestionsAsked{At: t0, ID: "q2", CallID: "c2", Questions: twoQuestions[:1], AgentID: "subagent-bab", AgentPath: []string{"Babbage"}},
		session.ApprovalRequested{At: t0, ID: "a1", Command: "git push", Justification: "agent Babbage: push"},
	)
	_, ok := s.PendingApproval()
	assert.True(t, ok, "the approval first")
	assert.Equal(t, "q1", pending(t, s).ID)

	s, _ = apply(s, session.ApprovalResolved{At: t0, ID: "a1", Decision: "decline"}, session.QuestionsAnswered{At: t0, ID: "q1", Skipped: true})
	assert.Equal(t, "Babbage", pending(t, s).Asker())
}

// TestSubagentQuestions_OpenTheAgent: ctrl+o opens the asking agent's
// transcript under the questions, and ctrl+o again goes back; alt+←
// only goes back. The main agent's own questions have no agent to open.
func TestSubagentQuestions_OpenTheAgent(t *testing.T) {
	s, effects := apply(childAsked(t), state.QuestionAgent{Back: true})
	assert.Empty(t, effects, "alt+← on the main view stays")

	s, effects = apply(s, state.QuestionAgent{})
	assert.Equal(t, []state.Effect{state.EffViewAgent{ID: "subagent-ada"}}, effects)
	assert.False(t, s.AskerShown(), "not until the view opens")
	s, _ = apply(s, state.AgentViewOpened{ID: "subagent-ada", Nickname: "Ada"})
	assert.True(t, s.AskerShown())
	assert.Equal(t, "q1", pending(t, s).ID, "the questions stay")

	s, effects = apply(s, state.QuestionAgent{Back: true})
	assert.Equal(t, []state.Effect{state.EffCloseAgentView{}}, effects)
	assert.Nil(t, s.View)
	assert.False(t, s.AskerShown())

	s, _ = apply(s, state.QuestionAgent{}, state.AgentViewOpened{ID: "subagent-ada", Nickname: "Ada"})
	_, effects = apply(s, state.QuestionAgent{})
	assert.Equal(t, []state.Effect{state.EffCloseAgentView{}}, effects, "ctrl+o goes back too")

	own, _ := apply(state.New(t0),
		session.SessionOpened{At: t0, ID: "s1", Settings: settings()},
		core.RunStarted{At: t0, RunID: "r1"},
		session.QuestionsAsked{At: t0, ID: "q1", CallID: "c1", Questions: twoQuestions},
	)
	_, effects = apply(own, state.QuestionAgent{})
	assert.Empty(t, effects)
}

// TestSubagentQuestions_AnswerInTheView: questions answered in the
// agent's view leave the view open, as the user chose it; questions
// answered before the view opened call it off, so it does not move the
// user later.
func TestSubagentQuestions_AnswerInTheView(t *testing.T) {
	s, _ := apply(childAsked(t), state.QuestionAgent{}, state.AgentViewOpened{ID: "subagent-ada", Nickname: "Ada"})
	s, effects := apply(s, session.QuestionsAnswered{At: t0, ID: "q1", Skipped: true})
	assert.Empty(t, effects)
	require.NotNil(t, s.View)
	assert.Equal(t, "subagent-ada", s.View.ID)
	assert.Empty(t, s.AskerView)

	s, effects = apply(childAsked(t), state.QuestionAgent{})
	require.Equal(t, []state.Effect{state.EffViewAgent{ID: "subagent-ada"}}, effects)
	s, effects = apply(s, session.QuestionsAnswered{At: t0, ID: "q1", Skipped: true})
	assert.Equal(t, []state.Effect{state.EffCancelAgentView{}}, effects, "the open still on its way is called off")
	assert.Nil(t, s.View)

	// A view the user had open before stays, and its watch too.
	s, _ = apply(childAsked(t), state.AgentViewOpened{ID: "subagent-bab", Nickname: "Babbage"}, state.QuestionAgent{})
	s, effects = apply(s, session.QuestionsAnswered{At: t0, ID: "q1", Skipped: true})
	assert.Equal(t, []state.Effect{state.EffCancelAgentView{}}, effects)
	require.NotNil(t, s.View)
	assert.Equal(t, "subagent-bab", s.View.ID)

	s, _ = apply(childAsked(t), state.AgentViewOpened{ID: "subagent-bab", Nickname: "Babbage"}, state.QuestionAgent{})
	s, effects = apply(s, state.QuestionAgent{})
	assert.Equal(t, []state.Effect{state.EffCancelAgentView{}}, effects, "ctrl+o before the view opens calls it off")
	require.NotNil(t, s.View)
	assert.Equal(t, "subagent-bab", s.View.ID)
}

// TestSubagentQuestions_SkippedInTheAgentsTranscript: the agent's own
// transcript shows a skipped call as skipped.
func TestSubagentQuestions_SkippedInTheAgentsTranscript(t *testing.T) {
	s, _ := apply(state.New(t0),
		session.SessionOpened{At: t0, ID: "subagent-ada", Settings: settings()},
		core.RunStarted{At: t0, RunID: "r1"},
		core.ToolCalled{At: t0, CallID: "c1", Name: engine.QuestionToolName, Arguments: `{"questions":[{"id":"strategy","header":"Migration","question":"Which way?","options":[]}]}`},
		engine.QuestionsAnswered{At: t0, CallID: "c1", Questions: twoQuestions[:1], Skipped: true},
	)
	i := len(s.Items) - 1
	for ; i >= 0 && s.Items[i].Key != "call:c1"; i-- {
	}
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, []string{"skipped"}, s.Items[i].Answers)
}

// TestSubagentQuestions_Wait: the status line names the asking agent and
// says esc skips, not that it interrupts.
func TestSubagentQuestions_Wait(t *testing.T) {
	w, ok := childAsked(t).AskerWait()
	require.True(t, ok, "also while the main agent is idle")
	assert.Equal(t, "esc to skip", w.Hint)
	approving, _ := apply(childAsked(t), session.ApprovalRequested{At: t0, ID: "a1", Command: "git push"})
	_, ok = approving.AskerWait()
	assert.False(t, ok, "an approval shows first, where esc declines")

	s, _ := apply(childAsked(t), core.RunStarted{At: t0, RunID: "r1"})
	w, ok = s.CurrentWait()
	require.True(t, ok)
	assert.Equal(t, "Waiting for your answer to Ada › Rex", w.What)
	assert.Equal(t, "esc to skip", w.Hint)
}
