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
// them; text left in the composer by questions that ended comes first.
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

		want := "look at [Image #1]"
		if left != "" {
			want = left + "\n" + want
		}
		assert.Equal(t, want, m.composer.Value())
		assert.Equal(t, []images.Image{img}, m.st.Attached, "the images are back")
	}
}
