package bubble

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestClosedSidePanelDropsLateAnswer(t *testing.T) {
	m := New(t.Context(), Deps{})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 23})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.sideFlight = 1
	m.side = &sidePanel{pending: "sensitive", cancel: cancel, id: 1}
	m.side.chat.Add("old question", "old answer")
	previous := m.side
	m.closeSide()
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	assert.Empty(t, previous.chat.Pairs)
	assert.Empty(t, previous.pending)

	m.side = &sidePanel{entry: newComposer(m.cache.Styles())}
	m.sizeSide()
	pageUpdate(&m, sideReply{id: 1, text: "stale answer"})
	assert.Empty(t, m.side.chat.Pairs)
	assert.Zero(t, m.sideFlight)
	m.st, _ = state.Reduce(m.st, session.QuestionsAsked{ID: "ask", Questions: []engine.Question{{Question: "Main question?"}}})
	assert.Contains(t, m.View().Content, "Main needs you")
	pageUpdate(&m, term.KeyPressMsg{Code: 'y', Text: "y"})
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEscape})
	assert.Nil(t, m.side)
	assert.Empty(t, m.composer.Value())
	_, stillWaiting := m.st.PendingQuestions()
	assert.True(t, stillWaiting)
}
