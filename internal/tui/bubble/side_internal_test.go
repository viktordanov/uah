package bubble

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/composer"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestSideInlineBudgetBeforeLayout(t *testing.T) {
	m := New(t.Context(), Deps{})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 23})
	huge := strings.Repeat("x", engine.SideQuestionBytes+1)
	for _, tt := range []struct{ draft, insert string }{
		{"/btw ", huge},
		{"", "/btw " + huge},
		{"", "/btw\r\n" + huge},
		{"", "/btw\u00a0" + huge},
		{"/bt", "w\u3000" + huge},
		{"/bt", "w " + huge},
		{"/btw ", strings.Repeat("\t", engine.SideQuestionBytes/4+1)},
	} {
		m.composer.SetValue(tt.draft)
		pageUpdate(&m, term.PasteMsg{Content: tt.insert})
		require.Equal(t, tt.draft, m.composer.Value())
		require.NotNil(t, m.st.Toast)
	}
	m.composer.SetValue("/btw ")
	pageUpdate(&m, term.KeyPressMsg{Code: 'x', Text: huge})
	require.Equal(t, "/btw ", m.composer.Value())
	pageUpdate(&m, term.PasteMsg{Content: huge[1:]})
	require.Equal(t, "/btw "+huge[1:], m.composer.Value())
	full := "/btw\u3000" + huge[1:]
	m.composer.Reset()
	pageUpdate(&m, term.PasteMsg{Content: full})
	require.Equal(t, full, m.composer.Value())
	m.composer.SetValue("ordinary ")
	pageUpdate(&m, term.PasteMsg{Content: huge})
	require.Equal(t, "ordinary "+huge, m.composer.Value())
}

func TestSidePasteKeepsQuestionPrivate(t *testing.T) {
	for _, separator := range []string{"\v", "\f", "\u0085", "\r\n", "\t", "\u00a0", "\u3000"} {
		m := New(t.Context(), Deps{})
		pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 23})
		m.sess = &session.Session{} // inspect the queued question without running the request
		m.st.SessionID = "main"
		history := m.st.History
		pageUpdate(&m, term.PasteMsg{Content: "/btw" + separator + "private?"})
		pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEnter})
		assert.Equal(t, history, m.st.History, "separator %q", separator)
		if assert.NotNil(t, m.side, "separator %q", separator) {
			assert.Equal(t, "private?", m.side.pending)
			m.closeSide()
		}
	}
}

func TestSidePasteUsesInsertionPoint(t *testing.T) {
	m := New(t.Context(), Deps{})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 23})
	paste := term.PasteMsg{Content: "/btw " + strings.Repeat("x", engine.SideQuestionBytes+1)}
	m.composer.SetValue("chat!")
	m.composer.Press(composer.Key{Name: "shift+left"})
	pageUpdate(&m, paste)
	require.Equal(t, "chat"+paste.Content, m.composer.Value(), "a quote inside an ordinary draft")
	m.composer.SetValue("suffix")
	m.composer.CursorStart()
	pageUpdate(&m, paste)
	require.Equal(t, "suffix", m.composer.Value(), "a command before existing text")
}

func TestSideDraftIsNeverAQuestionAnswer(t *testing.T) {
	m := New(t.Context(), Deps{})
	m.ticking = true
	m.st, _ = state.Reduce(m.st, session.QuestionsAsked{ID: "ask", Questions: []engine.Question{{Question: "Which file?"}}})
	m.composer.SetValue("/btw private answer")
	for _, key := range []rune{term.KeyEnter, term.KeyTab, term.KeyDown, term.KeyUp} {
		next, cmd := m.onKey(term.KeyPressMsg{Code: key})
		m = next.(Model)
		require.Nil(t, cmd)
		q, ok := m.st.PendingQuestions()
		require.True(t, ok)
		require.False(t, q.Sent)
		require.Equal(t, "/btw private answer", m.composer.Value())
	}
}

func TestSideApprovalCannotUsePanelInput(t *testing.T) {
	m := New(t.Context(), Deps{})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 23})
	m.st.SessionID = "main"
	m.st, _ = state.Reduce(m.st, session.ApprovalRequested{ID: "ask", Command: "review action"})
	m.side = &sidePanel{entry: newComposer(m.cache.Styles())}
	m.sizeSide()
	v := m.View()
	require.Nil(t, v.OnDraw)
	require.Contains(t, v.Content, "Main needs you")
	pageUpdate(&m, term.KeyPressMsg{Code: 'y', Text: "y"})
	pageUpdate(&m, term.PasteMsg{Content: " private draft"})
	require.Equal(t, "y private draft", m.side.entry.Value())
	pageUpdate(&m, term.KeyPressMsg{Code: 'c', Mod: term.ModCtrl})
	a, pending := m.st.PendingApproval()
	require.True(t, pending)
	require.False(t, a.Answered)
	require.Empty(t, m.composer.Value())
	require.Nil(t, m.side)
	require.NotContains(t, m.View().Content, "private draft")
}

func TestSideSessionChangeDropsDraftAndReply(t *testing.T) {
	m := New(t.Context(), Deps{})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 23})
	m.st.SessionID = "old"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m.sideFlight = 8
	m.side = &sidePanel{entry: newComposer(m.cache.Styles()), pending: "private pending", id: 8, cancel: cancel}
	m.side.entry.SetValue("private draft")
	m.side.chat.Add("private question", "private answer")
	m.sizeSide()
	previous, panel := m, m.side
	m.st.SessionID = "new"
	m.syncSide(previous, term.KeyPressMsg{})
	require.Nil(t, m.side)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Empty(t, panel.entry.Value())
	require.Empty(t, panel.frame.Rows)
	pageUpdate(&m, sideReply{id: 8, text: "private late"})
	require.NotContains(t, m.View().Content, "private")
}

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
