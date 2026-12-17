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
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/term"
)

// TestSearch_UnderAQuestion: a subagent's question that comes while ctrl+r
// search is open takes the footer and the cursor, as it takes the keys;
// once it closes, the search shows again with its cursor in the query.
func TestSearch_UnderAQuestion(t *testing.T) {
	var m term.Model = New(context.Background(), Deps{})
	m, _ = m.Update(term.WindowSizeMsg{Width: 100, Height: 30})
	lines := func() []string { return strings.Split(ansi.Strip(m.View().Content), "\n") }
	footer := func() string { l := lines(); return l[len(l)-1] }
	cursorLine := func() string {
		v := m.View()
		require.NotNil(t, v.Cursor)
		l := lines()
		require.Less(t, v.Cursor.Y, len(l))

		return l[v.Cursor.Y]
	}

	m, _ = m.Update(term.KeyPressMsg{Code: 'r', Mod: term.ModCtrl})
	require.Contains(t, footer(), "reverse-i-search:")
	require.Contains(t, cursorLine(), "reverse-i-search:", "the cursor is in the query")

	asked := session.QuestionsAsked{ID: "q1", Questions: []engine.Question{{ID: "q", Header: "Pick", Question: "Which?"}}, AgentID: "a1", AgentPath: []string{"Ada"}}
	m, _ = m.Update(eventsMsg{events: []core.Event{asked}})
	assert.NotContains(t, footer(), "reverse-i-search", "the question has the footer")
	assert.NotContains(t, cursorLine(), "reverse-i-search", "and the cursor, in its answer")
	m, _ = m.Update(term.KeyPressMsg{Code: 'x', Text: "x"})
	mm := m.(Model) //nolint:forcetypeassert // Update returns a Model
	assert.Equal(t, "x", mm.composer.Value(), "the answer takes the keys")

	m, _ = m.Update(eventsMsg{events: []core.Event{session.QuestionsAnswered{ID: "q1", Skipped: true}}})
	assert.Contains(t, footer(), "reverse-i-search:", "the search shows again")
	assert.Contains(t, cursorLine(), "reverse-i-search:")
}
