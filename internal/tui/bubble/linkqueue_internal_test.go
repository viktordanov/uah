package bubble

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// Leave the first resolver's reply in flight for the entire search. The
// search should keep reading, without starting another resolver per page.
func TestPageSearchSerializesLinks(t *testing.T) {
	const id, count = "search", 3*HistoryPageSize + 2
	page := messagePages(t, id, count, true)
	m := New(t.Context(), Deps{FileLinks: state.LinksPeek})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: id, Runs: page.Runs, OlderRuns: page.Older.Len()})
	m.st.Settings.Workspace = linkWorkspace(t)
	m.pages.reset(page.Older)
	m.ticking = true
	m.st, _ = state.Reduce(m.st, state.FindOpen{Query: "needle"})
	update := func(msg term.Msg) term.Cmd {
		next, cmd := m.Update(msg)
		m = next.(Model)

		return cmd
	}
	first := m.requestHistory()
	require.NotNil(t, first)
	cmd := update(first())
	require.NotNil(t, cmd)
	batch := cmd().(term.BatchMsg)
	require.Len(t, batch, 2)
	var delayed term.Msg
	var read olderMsg
	for _, cmd := range batch {
		msg := cmd()
		if page, ok := msg.(olderMsg); ok {
			read = page
		} else {
			delayed = msg
		}
	}
	require.NotNil(t, delayed)
	require.NotNil(t, read.request)
	for {
		cmd := update(read)
		require.NotNil(t, cmd)
		msg := cmd()
		if m.st.OlderRuns == 0 {
			require.IsType(t, state.Found{}, msg)
			require.Nil(t, update(msg))
			break
		}
		require.IsType(t, olderMsg{}, msg, "only the next page can run while the resolver is busy")
		read = msg.(olderMsg)
	}
	require.Len(t, m.st.Find.Keys, count)
	for reply := delayed.(linkResult); ; {
		require.LessOrEqual(t, len(reply.links.Messages), linkBatchSize)
		cmd := update(reply)
		if cmd == nil {
			break
		}
		reply = cmd().(linkResult)
	}
	require.Nil(t, m.links.active)
	require.Nil(t, m.links.keys)
	resolved := 0
	for _, item := range m.st.Items {
		if item.Text == linkText {
			require.Contains(t, item.Links, "same.go:1")
			resolved++
		}
	}
	require.Equal(t, count-1, resolved)
}

// A single page can have more answers than one dispatch can take.
func largeLinkPage(t *testing.T, workspace, text string) (*Model, term.Cmd) {
	t.Helper()
	m, older := pageWindow(t, 1)
	m.st.FileLinks = state.LinksPeek
	m.st.Settings.Workspace = workspace
	older.page.Runs = nil
	for i := range linkBatchSize + 1 {
		run := pagedRun(fmt.Sprint(i), 1)
		if i == linkBatchSize {
			text = linkText
		}
		run.Events = append(run.Events, core.AssistantMessage{Text: text, Final: true})
		older.page.Runs = append(older.page.Runs, run)
	}
	next, cmd := m.Update(older)
	*m = next.(Model)
	require.NotNil(t, cmd)
	require.Len(t, m.links.keys, linkBatchSize+1)
	require.Equal(t, linkBatchSize, m.links.active.count)

	return m, cmd
}

func TestPageLinksEmptyBatchReleasesQueue(t *testing.T) {
	for _, name := range []string{"no candidates", "missing workspace"} {
		t.Run(name, func(t *testing.T) {
			root := linkWorkspace(t)
			workspace, text := root, "No paths here"
			if name == "missing workspace" {
				workspace, text = filepath.Join(root, "gone"), linkText
			}
			m, cmd := largeLinkPage(t, workspace, text)
			first := cmd().(linkResult)
			require.Empty(t, first.links.Messages)
			m.st.Settings.Workspace = root
			next, last := m.Update(first)
			*m = next.(Model)
			require.NotNil(t, last)
			require.Len(t, m.links.keys, 1)
			key := m.links.keys[0]
			current := m.links.active
			pageUpdate(m, first) // a duplicate cannot release a newer batch
			require.Same(t, current, m.links.active)
			pageUpdate(m, last())
			require.Nil(t, m.links.active)
			require.Nil(t, m.links.keys)
			require.Contains(t, m.st.Items[m.st.Order(key)].Links, "same.go:1")
		})
	}
}

func TestPageLinksOffCancelsAndResumes(t *testing.T) {
	m, cmd := largeLinkPage(t, linkWorkspace(t), linkText)
	size := term.WindowSizeMsg{Width: 100, Height: 40}
	m.st.FileLinks = state.LinksOff
	pageUpdate(m, size)
	require.Nil(t, cmd(), "a delayed command must not resolve links while disabled")
	require.Nil(t, m.links.active)
	require.Len(t, m.links.keys, linkBatchSize+1)
	enable := func() term.Cmd {
		m.st.FileLinks = state.LinksPeek
		next, cmd := m.Update(size)
		*m = next.(Model)
		require.NotNil(t, cmd)

		return cmd
	}
	ready := enable()().(linkResult)
	m.st.FileLinks = state.LinksOff
	pageUpdate(m, size)
	cmd = enable()
	key := m.links.keys[0]
	current := m.links.active
	pageUpdate(m, ready)
	require.Same(t, current, m.links.active, "the previous batch has the same transcript generation")
	require.Empty(t, m.st.Items[m.st.Order(key)].Links)
	for cmd != nil {
		next, step := m.Update(cmd())
		*m, cmd = next.(Model), step
	}
	require.Nil(t, m.links.keys)
	require.Contains(t, m.st.Items[m.st.Order(key)].Links, "same.go:1")
}
