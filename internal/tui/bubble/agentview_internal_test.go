package bubble

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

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
		assert.Empty(t, m.keepDraft(""))
		assert.Empty(t, m.composer.Value(), "the picker has the composer")

		m.st, _ = state.Reduce(m.st, state.DraftChanged{Draft: "my answer"})
		assert.Empty(t, m.st.Attached, "an answer typed drops the images its text does not name")
		m.composer.SetValue(left)
		m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Canceled: true})
		m.keepDraft("q1")
		m.restoreDraft()

		assert.Equal(t, "look at [Image #1]", m.composer.Value())
		assert.Equal(t, []images.Image{img}, m.st.Attached, "the images are back")
	}
}

// TestKeepDraft_PendingImage: an image pasted just before a subagent's
// questions came, read and stored after they took the composer, goes to
// the draft put aside, not to the answer, and comes back with it; so does
// a failed paste's text.
func TestKeepDraft_PendingImage(t *testing.T) {
	img := images.Image{Label: "[Image #1]", Ref: strings.Repeat("a", 64) + ".png", Width: 2, Height: 2}
	late := images.Image{Ref: strings.Repeat("b", 64) + ".png", Width: 2, Height: 2}
	asked := session.QuestionsAsked{ID: "q1", Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?"}}, AgentID: "a1", AgentPath: []string{"Ada"}}
	m := New(context.Background(), Deps{})
	m.st.Attached = []images.Image{img}
	m.composer.SetValue("look at [Image #1]")
	m.st, _ = state.Reduce(m.st, asked)
	m.keepDraft("")

	next, _ := m.update(state.ImageAttached{Image: late})
	m = next.(Model)
	next, _ = m.update(state.ImageFailed{Err: assert.AnError, Text: "notes.txt"})
	m = next.(Model)
	assert.Empty(t, m.composer.Value(), "the answer gets neither")

	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft("q1")
	m.restoreDraft()
	assert.Equal(t, "look at [Image #1][Image #2] notes.txt", m.composer.Value())
	late.Label = "[Image #2]"
	assert.Equal(t, []images.Image{img, late}, m.st.Attached, "both images are back")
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
	m.keepDraft("")
	m.composer.SetValue("half an answer")
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Canceled: true})
	m.keepDraft("q1")
	m.restoreDraft()
	assert.Empty(t, m.composer.Value(), "the empty draft is back")

	m = New(context.Background(), Deps{})
	m.st, _ = state.Reduce(m.st, state.EnterShell{})
	require.True(t, m.st.Shell)
	m.composer.SetValue("ls")
	m.st, _ = state.Reduce(m.st, asked)
	m.keepDraft("")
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
	m.keepDraft("q1")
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
	m.keepDraft("")
	next, _ := m.update(withdrawnMsg{text: "a withdrawn message"})
	m = next.(Model)
	assert.Empty(t, m.composer.Value(), "the questions keep the composer")

	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "a1", Nickname: "Ada"})
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft("q1")
	m.restoreDraft()
	assert.Empty(t, m.composer.Value(), "not in Ada's view")

	next, _ = m.dispatch(state.SwitchAgent{Delta: -1})
	m = next.(Model)
	assert.Nil(t, m.st.View)
	assert.Equal(t, "a withdrawn message", m.composer.Value(), "back with the main agent")
}

// TestAgentView_ComposerInsideTheFrame: while the agent view shows framed,
// the composer is two cells narrower and the cursor one cell to the right,
// on the composer's row inside the frame; an approval that covers the view,
// or leaving it, gives the composer the whole width back.
func TestAgentView_ComposerInsideTheFrame(t *testing.T) {
	var m term.Model = New(context.Background(), Deps{})
	m, _ = m.Update(term.WindowSizeMsg{Width: 100, Height: 30})
	full := composerWidth(m)
	cursor := func() (int, string) {
		v := m.View()
		require.NotNil(t, v.Cursor)
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		require.Less(t, v.Cursor.Y, len(lines))

		return v.Cursor.X, lines[v.Cursor.Y]
	}
	x0, _ := cursor()

	next := make(chan core.Event)
	close(next)
	m, _ = m.Update(agentOpenedMsg{w: &session.AgentWatch{ID: "a1", Nickname: "Ada", Next: next, Stop: func() {}}})
	require.True(t, m.(Model).st.ViewShown())
	assert.Equal(t, full-2, composerWidth(m), "inside the frame")
	x, line := cursor()
	assert.Equal(t, x0+1, x)
	assert.True(t, strings.HasPrefix(line, "│λ"), "the cursor's row is the composer's, inside the frame: %q", line)

	m, _ = m.Update(eventsMsg{events: []core.Event{session.ApprovalRequested{ID: "p1", Command: "ls"}}})
	require.False(t, m.(Model).st.ViewShown(), "the approval shows the session's screen")
	assert.Equal(t, full, composerWidth(m))
	_, line = cursor()
	assert.True(t, strings.HasPrefix(line, "λ"), "no frame: %q", line)

	m, _ = m.Update(eventsMsg{events: []core.Event{session.ApprovalResolved{ID: "p1"}}})
	require.True(t, m.(Model).st.ViewShown())
	assert.Equal(t, full-2, composerWidth(m), "framed again")

	m, _ = m.Update(term.KeyPressMsg{Code: term.KeyLeft, Mod: term.ModAlt}) // back to the main agent
	require.Nil(t, m.(Model).st.View)
	assert.Equal(t, full, composerWidth(m), "back on the main view")
	x, _ = cursor()
	assert.Equal(t, x0, x)
}

func composerWidth(m term.Model) int {
	c := m.(Model).composer

	return c.Width()
}

// TestAgentView_CtrlOBack: ctrl+o in a view opened with /agents (no
// question) returns to the main view, and the band says so; on the main
// view with nothing asking it does nothing.
func TestAgentView_CtrlOBack(t *testing.T) {
	var m term.Model = New(context.Background(), Deps{})
	m, _ = m.Update(term.WindowSizeMsg{Width: 100, Height: 30})
	next := make(chan core.Event)
	close(next)
	m, _ = m.Update(agentOpenedMsg{w: &session.AgentWatch{ID: "a1", Nickname: "Ada", Next: next, Stop: func() {}}})
	require.True(t, m.(Model).st.ViewShown())
	assert.Contains(t, ansi.Strip(m.View().Content), "ctrl+o back to main · alt+← alt+→ switch agents")

	m, _ = m.Update(term.KeyPressMsg{Code: 'o', Mod: term.ModCtrl})
	assert.Nil(t, m.(Model).st.View, "back on the main view")
	assert.NotContains(t, ansi.Strip(m.View().Content), "AGENT VIEW")
	assert.Equal(t, 100-2, composerWidth(m), "the composer has the whole width again")

	m, _ = m.Update(term.KeyPressMsg{Code: 'o', Mod: term.ModCtrl})
	assert.Nil(t, m.(Model).st.View, "nothing asks: nothing opens")
}

// subagentAsks are a subagent's questions with the ID.
func subagentAsks(id, agent, name string) session.QuestionsAsked {
	return session.QuestionsAsked{ID: id, Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?",
		Options: []engine.QuestionOption{{Label: "A", Description: "a"}}}}, AgentID: agent, AgentPath: []string{name}}
}

// TestKeepDraft_OnePerView: a draft started in an agent view while the
// main agent's still waits aside is kept too when other questions come,
// and each comes back where it was written.
func TestKeepDraft_OnePerView(t *testing.T) {
	m := New(context.Background(), Deps{})
	m.composer.SetValue("to the main agent")
	m.st, _ = state.Reduce(m.st, subagentAsks("q1", "a1", "Ada"))
	m.keepDraft("")
	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "a1", Nickname: "Ada"})
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft("q1")
	m.restoreDraft()
	require.Empty(t, m.composer.Value())

	m.composer.SetValue("to Ada")
	m.st, _ = state.Reduce(m.st, subagentAsks("q2", "a2", "Rex"))
	m.keepDraft("")
	assert.Empty(t, m.composer.Value(), "Rex's questions take the composer")
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q2", Skipped: true})
	m.keepDraft("q2")
	m.restoreDraft()
	assert.Equal(t, "to Ada", m.composer.Value(), "back in Ada's view")

	m.composer.Reset()
	next, _ := m.dispatch(state.SwitchAgent{Delta: -1})
	m = next.(Model)
	require.Nil(t, m.st.View)
	assert.Equal(t, "to the main agent", m.composer.Value(), "and the main agent's with the main agent")
}

// TestKeepDraft_OnlyInItsSession: a main agent's draft put aside never
// comes back in another session.
func TestKeepDraft_OnlyInItsSession(t *testing.T) {
	m := New(context.Background(), Deps{})
	m.st, _ = state.Reduce(m.st, session.SessionOpened{ID: "s1"})
	m.composer.SetValue("for s1")
	m.st, _ = state.Reduce(m.st, subagentAsks("q1", "a1", "Ada"))
	m.keepDraft("")
	m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "a1", Nickname: "Ada"})
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft("q1")

	m.st, _ = state.Reduce(m.st, session.SessionOpened{ID: "s2"})
	m.st.View = nil
	m.restoreDraft()
	assert.Empty(t, m.composer.Value(), "not in s2")
	m.st, _ = state.Reduce(m.st, session.SessionOpened{ID: "s1"})
	m.restoreDraft()
	assert.Equal(t, "for s1", m.composer.Value(), "back in s1")
}

// TestKeepDraft_AfterTheMainAgentsQuestions: esc on the main agent's
// questions leaves the user's text as a draft; a subagent's questions
// queued behind them take the composer and keep that draft.
func TestKeepDraft_AfterTheMainAgentsQuestions(t *testing.T) {
	m := New(context.Background(), Deps{})
	main := subagentAsks("q0", "", "")
	main.AgentPath = nil
	m.st, _ = state.Reduce(m.st, main)
	m.st, _ = state.Reduce(m.st, subagentAsks("q1", "a1", "Ada"))
	m.keepDraft("")
	m.composer.SetValue("my own words")
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q0", Canceled: true})
	m.keepDraft("q0")
	assert.Empty(t, m.composer.Value(), "Ada's questions take the composer")
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Skipped: true})
	m.keepDraft("q1")
	m.restoreDraft()
	assert.Equal(t, "my own words", m.composer.Value())
}

// TestAgentView_ReopenAfterACancel: the shown view's watch, opened again
// after its events ended, is kept though a ctrl+o view still opening was
// called off meanwhile; the called-off one is stopped.
func TestAgentView_ReopenAfterACancel(t *testing.T) {
	m := Model{viewIntent: 1, watchIntent: 1}
	m.st.View = &state.AgentView{ID: "a", St: &state.State{}}
	m.apply([]state.Effect{state.EffViewAgent{ID: "b"}, state.EffCancelAgentView{}})
	stopped := false
	b := &session.AgentWatch{ID: "b", Next: make(chan core.Event), Stop: func() { stopped = true }}
	next, _ := m.onAgentOpened(agentOpenedMsg{w: b, intent: 2})
	assert.True(t, stopped, "the called-off view")
	m = next.(Model)

	events := make(chan core.Event)
	close(events)
	a := &session.AgentWatch{ID: "a", Nickname: "Ada", Next: events, Stop: func() {}}
	next, cmd := m.onAgentOpened(agentOpenedMsg{w: a, intent: 1, reopen: true})
	assert.NotNil(t, cmd)
	assert.Same(t, a, next.(Model).watch, "the shown view follows its agent again")
}

// TestKeepDraft_NextQuestionsStartEmpty: when other questions follow ones
// that ended unanswered, the answer begun for those is cleared, and the
// draft kept stays kept; a paste while an approval covers the questions
// does not reach the answer.
func TestKeepDraft_NextQuestionsStartEmpty(t *testing.T) {
	m := New(context.Background(), Deps{})
	m.composer.SetValue("my draft")
	m.st, _ = state.Reduce(m.st, subagentAsks("q1", "a1", "Ada"))
	m.st, _ = state.Reduce(m.st, subagentAsks("q2", "a2", "Rex"))
	m.keepDraft("")
	next, _ := m.onKey(term.KeyPressMsg{Code: '2', Text: "2"}) // "Type your own answer"
	m = next.(Model)
	next, _ = m.onPaste(term.PasteMsg{Content: "half an answer"})
	m = next.(Model)
	require.Equal(t, "half an answer", m.composer.Value())

	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q1", Canceled: true})
	m.keepDraft("q1")
	assert.Empty(t, m.composer.Value(), "Rex's questions start empty")

	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "p1", Command: "ls"})
	next, _ = m.onPaste(term.PasteMsg{Content: "pasted"})
	m = next.(Model)
	assert.Empty(t, m.composer.Value(), "the approval covers the answer")

	m.st, _ = state.Reduce(m.st, session.ApprovalResolved{ID: "p1"})
	m.st, _ = state.Reduce(m.st, session.QuestionsAnswered{ID: "q2", Skipped: true})
	m.keepDraft("q2")
	m.restoreDraft()
	assert.Equal(t, "my draft", m.composer.Value())
}
