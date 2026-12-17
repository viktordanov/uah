package render

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

// In compact view the run and turn headings disappear. The first visible
// row is a patch, then another hidden turn and a one-line shell call.
func pageBeginningWithEdit() state.State {
	var lines []patch.DiffLine
	for i := range 12 {
		lines = append(lines, patch.DiffLine{Kind: "+", New: i + 1, Text: fmt.Sprintf("marker%02d", i+1)})
	}
	run := session.LoadedRun{
		Record: harness.RunRecord{Complete: true, Result: core.Result{Request: core.Request{RunID: "page-run", SessionID: "page"}, Status: core.StatusOK}},
		Events: []core.Event{
			core.TurnStarted{Turn: 1},
			core.ToolCalled{CallID: "edit", Name: "apply_patch"},
			engine.PatchApplied{CallID: "edit", Files: []patch.FileDiff{{Op: "add", Path: "notes.md", Added: len(lines), Hunks: []patch.DiffHunk{{Lines: lines}}}}},
			core.ToolFinished{CallID: "edit", OK: true},
			core.TurnStarted{Turn: 2},
			core.ToolCalled{CallID: "cmd", Name: "Bash", Label: "pwd"},
			core.ToolFinished{CallID: "cmd", OK: true, Detail: "exit 0"},
			core.UserMessage{ID: "later", Text: "later input"},
		},
	}
	s, _ := state.Reduce(longTranscript(0), state.HistoryLoaded{SessionID: "page", Runs: []session.LoadedRun{run}, OlderRuns: 2})

	s.NoToolGroups = true // exercise the original multiline diff at the page boundary
	return s
}

// Select a few cells of a diff while a read is pending. The finish line
// on the older page adds a separator above the patch, outside the pin.
func TestPendingPageKeepsEditAnchorAndSelection(t *testing.T) {
	s, c := pageBeginningWithEdit(), NewCache(Amber)
	f := Frame{Width: 100, Height: 13, Composer: "λ ", ComposerHeight: 1}
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1 << 20})
	Screen(s, c, f)
	pos, below := c.Anchor()
	require.Equal(t, "call:edit", pos.Key)
	require.Contains(t, ansi.Strip(c.window[0]), "notes.md")
	header := c.rows[0]
	require.Positive(t, below)
	s, _ = state.Reduce(s, state.Anchored{At: pos, Scroll: below, Width: f.Width, Height: f.Height})
	const target = "marker03"
	y := slices.IndexFunc(c.window, func(line string) bool { return strings.Contains(line, target) })
	require.GreaterOrEqual(t, y, 0)
	prefix, _, _ := strings.Cut(ansi.Strip(c.window[y]), target)
	start, line, ok := c.At(ansi.StringWidth(prefix), c.top+y, false)
	require.True(t, ok)
	end := start
	end.Col += len(target) - 1
	s, _ = state.Reduce(s, state.MousePress{At: end, Text: line, When: s.Now})
	s, _ = state.Reduce(s, state.MouseDrag{At: start})
	text, _ := SelectedText(s, c, f)
	require.Equal(t, target, text)
	Screen(s, c, f)
	before := slices.Clone(c.window)

	s, _ = state.Reduce(s, earlierPage(s))
	Screen(s, c, f)
	assert.True(t, slices.Equal(before, c.window), "the same text stays highlighted under the mouse")
	assert.Equal(t, pos, c.bottom)
	assert.Equal(t, below, c.scrolled)
	text, _ = SelectedText(s, c, f)
	assert.Equal(t, target, text)
	// Continue the drag with a fresh position from the new frame.
	from, _, ok := c.At(start.Col+4, c.top+y, false)
	require.True(t, ok)
	s, _ = state.Reduce(s, state.MouseDrag{At: from})
	s, _ = state.Reduce(s, state.MouseRelease{})
	text, _ = SelectedText(s, NewCache(Amber), f)
	assert.Equal(t, "er03", text)
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
	Screen(s, c, f)
	assert.Empty(t, c.window[0], "the added separator still takes one physical row")
	assert.Contains(t, ansi.Strip(c.window[1]), "notes.md")
	assert.Equal(t, state.TextPos{Key: header.Key}, c.rows[0])
	assert.Equal(t, header, c.rows[1])
}

// Hiding the intervening turn adds the patch's trailing separator to an
// otherwise ordinary one-line item. Showing the turn removes it again.
func TestPinnedOneLineToolAcrossSpacingChange(t *testing.T) {
	s, c := pageBeginningWithEdit(), NewCache(Amber)
	f := Frame{Width: 100, Height: 40, Composer: "λ ", ComposerHeight: 1}
	s, _ = state.Reduce(s, state.ToggleDetails{})
	Screen(s, c, f)
	y := slices.IndexFunc(c.window, func(line string) bool { return strings.Contains(line, "pwd") })
	require.GreaterOrEqual(t, y, 0)
	at, _, ok := c.At(0, c.top+y, false)
	require.True(t, ok)
	require.Equal(t, "call:cmd", at.Key)
	f.Height = 12
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
	s, _ = state.Reduce(s, state.Anchored{At: at, Scroll: 1, Width: f.Width, Height: f.Height})
	for range 2 {
		s, _ = state.Reduce(s, state.ToggleDetails{})
		Screen(s, c, f)
		last := len(c.window) - 1
		assert.Equal(t, at, c.bottom)
		assert.Contains(t, ansi.Strip(c.window[last]), "pwd")
		assert.Equal(t, !s.Details, c.window[last-1] == "")
		s, _ = state.Reduce(s, c.AnchorReport(f.Width, f.Height))
	}
}
