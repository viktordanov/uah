package bubble

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func groupedRun(n int) session.LoadedRun {
	r := pagedRun("one", 5)
	for i := 1; i <= n; i++ {
		id := fmt.Sprint(i)
		r.Events = append(r.Events, core.TurnStarted{Turn: i}, core.ModelResponded{Turn: i},
			core.ToolCalled{CallID: id, Name: "Bash", Label: "git show rev-" + id},
			core.ToolFinished{CallID: id, OK: true, Detail: "exit 0"})
	}
	r.Events = append(r.Events, core.AssistantMessage{Text: "I found the change."},
		core.ToolCalled{CallID: "edit", Name: "apply_patch"},
		engine.PatchApplied{CallID: "edit", Files: []patch.FileDiff{{Op: "add", Path: "build.txt", Added: 1, Hunks: []patch.DiffHunk{{Lines: []patch.DiffLine{{Kind: "+", New: 1, Text: "fixed build"}}}}}}},
		core.ToolFinished{CallID: "edit", OK: true, Detail: "completed"},
		core.AssistantMessage{Text: "Build fixed.", Final: true})
	return r
}

func groupModel(t *testing.T, n int, child bool) *Model {
	t.Helper()
	m := New(t.Context(), Deps{Mouse: true})
	r := []session.LoadedRun{groupedRun(n)}
	if child {
		m.st, _ = state.Reduce(m.st, state.AgentViewOpened{ID: "one", Nickname: "Ada", History: r})
	} else {
		m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "page", Runs: r})
	}
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 26})
	return &m
}

func groupCell(t *testing.T, m *Model, needle string) (int, int) {
	t.Helper()
	screen := ansi.Strip(m.View().Content)
	for y, line := range strings.Split(screen, "\n") {
		if i := strings.Index(line, needle); i >= 0 {
			return ansi.StringWidth(line[:i]), y
		}
	}
	t.Fatalf("%q missing from:\n%s", needle, screen)
	return 0, 0
}

func groupClickAt(m *Model, x, y int) {
	pageUpdate(m, term.MouseClickMsg{X: x, Y: y, Button: term.MouseLeft})
	pageUpdate(m, term.MouseReleaseMsg{X: x, Y: y, Button: term.MouseLeft})
}

func TestClickToolGroup(t *testing.T) {
	for _, child := range []bool{false, true} {
		m := groupModel(t, 65, child)
		x, y := groupCell(t, m, "▶ Ran 65 commands")
		groupClickAt(m, x, y)
		_, now := groupCell(t, m, "▼ Ran 65 commands")
		assert.Equal(t, y, now, "keep the clicked header under the pointer when the first commands fit")
		groupCell(t, m, "git show rev-1")
		groupClickAt(m, x+5, now)
		groupCell(t, m, "▶ Ran 65 commands")
		assert.NotContains(t, m.View().Content, "git show")
		x, y = groupCell(t, m, "▶ Added build.txt")
		groupClickAt(m, x, y)
		groupCell(t, m, "fixed build")
		x, y = groupCell(t, m, "▼ Added build.txt")
		groupClickAt(m, x, y)
		groupCell(t, m, "▶ Added build.txt")
		assert.NotContains(t, m.View().Content, "fixed build")
	}
}

func TestGroupHeaderSelection(t *testing.T) {
	m := groupModel(t, 5, false)
	x, y := groupCell(t, m, "Ran 5 commands")
	groupClickAt(m, 72, y)
	groupCell(t, m, "▶ Ran 5 commands")
	pageUpdate(m, term.MouseClickMsg{X: x, Y: y, Button: term.MouseLeft})
	pageUpdate(m, term.MouseMotionMsg{X: x + 5, Y: y, Button: term.MouseLeft})
	pageUpdate(m, term.MouseReleaseMsg{X: x + 5, Y: y, Button: term.MouseLeft})
	require.NotNil(t, m.st.Selection)
	groupCell(t, m, "▶ Ran 5 commands")
	pageUpdate(m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
	groupCell(t, m, "git show rev-5")
	assert.NotContains(t, m.View().Content, "Ran 5 commands")
}
