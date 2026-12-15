package bubble

import (
	"fmt"
	"strings"
	"testing"
	"time"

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
		m := groupModel(t, 6, child)
		x, y := groupCell(t, m, "▶ Ran 6 commands")
		_, after := groupCell(t, m, "Build fixed.")
		groupClickAt(m, x, y)
		_, now := groupCell(t, m, "▼ Ran 6 commands")
		assert.Equal(t, y-6, now, "scroll down by the six newly visible rows")
		_, still := groupCell(t, m, "Build fixed.")
		assert.Equal(t, after, still)
		groupCell(t, m, "git show rev-1")
		groupCell(t, m, "git show rev-6")
		groupClickAt(m, x+5, now)
		_, closed := groupCell(t, m, "▶ Ran 6 commands")
		assert.Equal(t, y, closed)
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

func TestClickGroupKeepsReadingPosition(t *testing.T) {
	m := groupModel(t, 4, false)
	m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 3})
	*m = m.anchor()
	before := m.st.Anchor
	require.NotEmpty(t, before.Key)
	x, y := groupCell(t, m, "▶ Ran 4 commands")
	groupClickAt(m, x, y)
	_, open := groupCell(t, m, "▼ Ran 4 commands")
	assert.Equal(t, y-4, open)
	assert.Equal(t, before, m.st.Anchor)
	assert.False(t, m.st.NewBelow)
	groupClickAt(m, x, open)
	assert.Equal(t, before, m.st.Anchor)
}

func TestClickTallGroupShowsLastCommand(t *testing.T) {
	m := groupModel(t, 65, false)
	x, y := groupCell(t, m, "▶ Ran 65 commands")
	groupClickAt(m, x, y)
	groupCell(t, m, "git show rev-65")
	groupCell(t, m, "Build fixed.")
	assert.False(t, m.st.Pinned())
}

func TestClickGroupOnLastVisibleRow(t *testing.T) {
	m := groupModel(t, 8, false)
	x, y := groupCell(t, m, "▶ Ran 8 commands")
	header, _, ok := m.cache.At(x, y, false)
	require.True(t, ok)
	for range m.h {
		if m.st.Anchor.Key == header.Key {
			break
		}
		m.st, _ = state.Reduce(m.st, state.ScrollBy{Lines: 1})
		*m = m.anchor()
	}
	require.Equal(t, header.Key, m.st.Anchor.Key)
	x, y = groupCell(t, m, "▶ Ran 8 commands")
	groupClickAt(m, x, y)
	_, last := groupCell(t, m, "git show rev-8")
	assert.Equal(t, y, last)
	x, open := groupCell(t, m, "▼ Ran 8 commands")
	assert.Equal(t, y-8, open)
	groupClickAt(m, x, open)
	assert.Equal(t, header.Key, m.st.Anchor.Key)
}

func TestClickMixedGroupScrollsByRenderedHeight(t *testing.T) {
	m := New(t.Context(), Deps{Mouse: true})
	r := pagedRun("mixed", 6)
	r.Events = append(r.Events,
		core.ToolCalled{CallID: "s", Name: "SkillUse", Label: "testing"},
		core.ToolFinished{CallID: "s", OK: true},
		core.ToolCalled{CallID: "m", Name: "mcp__ctx__grep"},
		core.ToolFinished{CallID: "m", OK: true},
		engine.ToolOutput{CallID: "m", Result: "found the tests"},
		core.ToolCalled{CallID: "c", Name: "Bash", Label: "go test ./..."},
		core.ToolFinished{CallID: "c", Detail: "exit 1"},
		engine.ToolOutput{CallID: "c", Error: "test failed"},
		core.AssistantMessage{Text: "Checking the failure.", Final: true})
	m.st, _ = state.Reduce(m.st, state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{r}})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 26})
	x, y := groupCell(t, &m, "▶ 1 skill · 1 MCP call · 1 command · 1 failed")
	_, after := groupCell(t, &m, "Checking the failure.")
	groupClickAt(&m, x, y)
	_, open := groupCell(t, &m, "▼ 1 skill")
	_, last := groupCell(t, &m, "test failed")
	_, still := groupCell(t, &m, "Checking the failure.")
	assert.Equal(t, after, still)
	assert.Equal(t, y, last, "each result and error takes a row too")
	assert.Greater(t, y-open, 3)
	groupCell(t, &m, "found the tests")
	groupClickAt(&m, x, open)
	_, closed := groupCell(t, &m, "▶ 1 skill")
	assert.Equal(t, y, closed)
}

func TestClickLiveParallelGroup(t *testing.T) {
	m := New(t.Context(), Deps{Mouse: true})
	pageUpdate(&m, term.WindowSizeMsg{Width: 90, Height: 25})
	now := time.Now()
	emit := func(ev any) { m.st, _ = state.Reduce(m.st, ev) }
	emit(core.RunStarted{At: now, RunID: "batch"})
	for i := 1; i <= 7; i++ {
		id := fmt.Sprint(i)
		emit(core.ToolCalled{At: now, CallID: id, Name: "Bash", Label: "git show rev-" + id})
		emit(core.ToolStarted{At: now, CallID: id})
	}
	emit(state.Tick{Now: now.Add(4 * time.Second)})
	x, y := groupCell(t, &m, "▶ ")
	groupCell(t, &m, "git show rev-1 +6")
	groupClickAt(&m, x, y)
	groupCell(t, &m, "▼ Running 7 commands")
	check := func() {
		t.Helper()
		screen := ansi.Strip(m.View().Content)
		for i := 1; i <= 7; i++ {
			require.Equal(t, 1, strings.Count(screen, fmt.Sprintf("git show rev-%d", i)), "%s", screen)
		}
	}
	check()
	assert.Equal(t, 7, strings.Count(ansi.Strip(m.View().Content), "RUN "))
	for i, id := range []string{"4", "1", "2", "7", "5", "3", "6"} {
		emit(core.ToolFinished{At: now.Add(5 * time.Second), CallID: id, Name: "Bash", OK: true, Detail: "exit 0"})
		check()
		assert.Equal(t, 6-i, strings.Count(ansi.Strip(m.View().Content), "RUN "))
		if i == 0 {
			groupCell(t, &m, "▼ Ran 1 command · 6 running")
			pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
			check()
			pageUpdate(&m, term.KeyPressMsg{Code: 't', Mod: term.ModCtrl})
			groupCell(t, &m, "▼ Ran 1 command · 6 running")
		}
	}
	x, y = groupCell(t, &m, "▼ Ran 7 commands")
	groupClickAt(&m, x, y)
	groupCell(t, &m, "▶ Ran 7 commands")
	assert.NotContains(t, m.View().Content, "git show")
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
