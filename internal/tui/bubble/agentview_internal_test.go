package bubble

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// TestAgentView_EndedWatchDrains keeps reading an ended watch's batches
// until they close, so its batch goroutine never blocks on a send.
func TestAgentView_EndedWatchDrains(t *testing.T) {
	m := Model{watchGen: 2}
	batches := make(chan []core.Event, 1)
	_, cmd := m.onAgentEvents(agentEventsMsg{gen: 1, id: "a", batches: batches})
	require.NotNil(t, cmd, "a stale batch still reads the next one")

	batches <- []core.Event{core.AssistantMessage{Text: "late"}}
	msg := cmd()
	assert.Equal(t, 1, msg.(agentEventsMsg).gen, "the drain keeps the old generation")

	close(batches)
	_, cmd = m.onAgentEvents(msg.(agentEventsMsg))
	ended := cmd()
	assert.Equal(t, agentWatchEndedMsg{gen: 1, id: "a"}, ended)
	_, cmd = m.onAgentWatchEnded(ended.(agentWatchEndedMsg))
	assert.Nil(t, cmd, "an ended watch that is not shown is not reopened")
}

// TestAgentView_ClosedWatchStays: a shown agent whose session closed is
// reopened once, for its transcript, and then left as it is.
func TestAgentView_ClosedWatchStays(t *testing.T) {
	m := Model{watchGen: 1, watch: &session.AgentWatch{ID: "a"}}
	m.st.View = &state.AgentView{ID: "a"}
	_, cmd := m.onAgentWatchEnded(agentWatchEndedMsg{gen: 1, id: "a"})
	assert.NotNil(t, cmd, "an open agent's ended watch is reopened")

	m.watch.Closed = true
	_, cmd = m.onAgentWatchEnded(agentWatchEndedMsg{gen: 1, id: "a"})
	assert.Nil(t, cmd, "a closed agent's watch is not reopened again")
}

// TestAgentView_StaleOpenIsDropped: a watch that opens after a later view
// request (a close, another open, or answered questions that called off
// their ctrl+o view) is stopped and never shown.
func TestAgentView_StaleOpenIsDropped(t *testing.T) {
	stopped := false
	w := &session.AgentWatch{ID: "a", Nickname: "Ada", Next: make(chan core.Event), Stop: func() { stopped = true }}
	m := Model{viewIntent: 2}
	next, cmd := m.onAgentOpened(agentOpenedMsg{w: w, intent: 1})
	assert.Nil(t, cmd)
	assert.True(t, stopped, "the stale watch is stopped")
	assert.Nil(t, next.(Model).st.View, "the view did not move")
	assert.Nil(t, next.(Model).watch)
}

// TestKeepDraft_KeepsImages: a draft put aside for a subagent's questions
// comes back with its images, though an answer typed meanwhile dropped
// them, and as it was: an answer left by questions that ended unanswered
// is never joined to it, since the draft may be a shell command.
func TestKeepDraft_KeepsImages(t *testing.T) {
	img := images.Image{Label: "[Image #1]", Ref: strings.Repeat("a", 64) + ".png", Width: 2, Height: 2}
	asked := session.QuestionsAsked{ID: "q1", Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?"}}, AgentID: "a1", AgentPath: []string{"Ada"}}
	for _, left := range []string{"", "my answer"} {
		m := New(context.Background(), Deps{})
		m.st.Attached = []images.Image{img}
		m.composer.SetValue("look at [Image #1]")
		m.st, _ = state.Reduce(m.st, asked)
		assert.Empty(t, m.keepDraft(false))
		assert.Empty(t, m.composer.Value(), "the picker has the composer")

		m.st, _ = state.Reduce(m.st, state.DraftChanged{Draft: "my answer"})
		assert.Empty(t, m.st.Attached, "an answer typed drops the images its text does not name")
		m.composer.SetValue(left)
		m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Canceled: true})
		m.keepDraft(true)
		m.restoreDraft()

		assert.Equal(t, "look at [Image #1]", m.composer.Value())
		assert.Equal(t, []images.Image{img}, m.st.Attached, "the images are back")
	}
}

// TestQuestionKeys_OverAPanel: while a subagent's question takes an answer
// of the user's own, letters and pastes go to the answer, not to a panel
// the question covers; and the scroll keys move only the transcript shown
// under the question, never an agent view hidden beneath it.
func TestQuestionKeys_OverAPanel(t *testing.T) {
	m := New(context.Background(), Deps{})
	m.st, _ = state.Reduce(m.st, session.QuestionsAsked{ID: "q1", Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?",
		Options: []engine.QuestionOption{{Label: "A", Description: "a"}}}}, AgentID: "a1", AgentPath: []string{"Ada"}})
	m.st.ModelPicker = &state.ModelPicker{}
	next, _ := m.onKey(term.KeyPressMsg{Code: '2', Text: "2"}) // "Type your own answer"
	m = next.(Model)
	require.True(t, func() bool { q, _ := m.st.PendingQuestions(); return q.Typing() }())
	next, _ = m.onKey(term.KeyPressMsg{Code: 'x', Text: "x"})
	m = next.(Model)
	next, _ = m.onPaste(term.PasteMsg{Content: "yz"})
	m = next.(Model)
	assert.Equal(t, "xyz", m.composer.Value())

	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "b1", Nickname: "Babbage"})
	next, _ = m.onKey(term.KeyPressMsg{Code: term.KeyPgUp})
	assert.Equal(t, 0, next.(Model).st.View.St.Scroll, "Babbage's view is not the one shown")
	assert.Positive(t, next.(Model).st.Scroll, "the session's transcript, shown under the question, scrolls")
}

// TestKeepDraft_ShellAndEmpty: the questions own the composer even when it
// was empty, so an answer left by questions that ended unanswered never
// stays to be sent; and keys typed into the answer never change the
// composer's mode, so a shell command put aside comes back as one.
func TestKeepDraft_ShellAndEmpty(t *testing.T) {
	asked := session.QuestionsAsked{ID: "q1", Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?",
		Options: []engine.QuestionOption{{Label: "A", Description: "a"}}}}, AgentID: "a1", AgentPath: []string{"Ada"}}
	m := New(context.Background(), Deps{})
	m.st, _ = state.Reduce(m.st, asked)
	m.keepDraft(false)
	m.composer.SetValue("half an answer")
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Canceled: true})
	m.keepDraft(true)
	m.restoreDraft()
	assert.Empty(t, m.composer.Value(), "the empty draft is back")

	m = New(context.Background(), Deps{})
	m.st, _ = state.Reduce(m.st, state.EnterShell{})
	require.True(t, m.st.Shell)
	m.composer.SetValue("ls")
	m.st, _ = state.Reduce(m.st, asked)
	m.keepDraft(false)
	assert.False(t, m.st.Shell, "shell mode waits aside: the answer is not a command")
	next, _ := m.onKey(term.KeyPressMsg{Code: '2', Text: "2"}) // "Type your own answer"
	m = next.(Model)
	next, _ = m.onKey(term.KeyPressMsg{Code: term.KeyBackspace})
	m = next.(Model)
	next, _ = m.onKey(term.KeyPressMsg{Code: 'x', Text: "x"})
	m = next.(Model)
	assert.Equal(t, "x", m.composer.Value(), "backspace on the empty answer stays in the answer")
	next, _ = m.onKey(term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
	m = next.(Model)
	assert.Empty(t, m.composer.Value(), "ctrl+c clears the answer")
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft(true)
	m.restoreDraft()
	assert.Equal(t, "ls", m.composer.Value())
	assert.True(t, m.st.Shell, "still a shell command")
}

// TestAgentView_CancelKeepsTheShownWatch: calling off a view still opening
// leaves the shown watch able to reopen.
func TestAgentView_CancelKeepsTheShownWatch(t *testing.T) {
	m := Model{viewIntent: 1, watchIntent: 1}
	m.apply([]state.Effect{state.EffViewAgent{ID: "b"}, state.EffCancelAgentView{}})
	assert.Equal(t, 3, m.viewIntent, "the open for b is stale")
	assert.Equal(t, m.viewIntent, m.watchIntent, "the shown watch's reopen is current")
}

// TestKeepDraft_BackWhereItWasWritten: questions answered in the asking
// agent's view (ctrl+o) leave the view open, and the main agent's draft
// waits until the composer talks to the main agent again; a message
// withdrawn just before the questions came becomes the draft put aside.
func TestKeepDraft_BackWhereItWasWritten(t *testing.T) {
	asked := session.QuestionsAsked{ID: "q1", Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?",
		Options: []engine.QuestionOption{{Label: "A", Description: "a"}}}}, AgentID: "a1", AgentPath: []string{"Ada"}}
	m := New(context.Background(), Deps{})
	m.composer.SetValue("to the main agent")
	m.st, _ = state.Reduce(m.st, asked)
	m.keepDraft(false)
	next, _ := m.update(withdrawnMsg{text: "a withdrawn message"})
	m = next.(Model)
	assert.Empty(t, m.composer.Value(), "the questions keep the composer")

	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "a1", Nickname: "Ada"})
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft(true)
	m.restoreDraft()
	assert.Empty(t, m.composer.Value(), "not in Ada's view")

	next, _ = m.dispatch(state.SwitchAgent{Delta: -1})
	m = next.(Model)
	assert.Nil(t, m.st.View)
	assert.Equal(t, "a withdrawn message", m.composer.Value(), "back with the main agent")
}
