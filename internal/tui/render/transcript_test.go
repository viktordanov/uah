package render_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

func commandSequence(n int) state.State {
	s := apply(base(), core.UserMessage{ID: "prompt", Text: "Why is the build slow?\nKeep changes local."},
		core.AssistantMessage{Text: "I'll check the recent builds."})
	for i := 1; i <= n; i++ {
		s = apply(s, core.TurnStarted{Turn: i}, core.ModelResponded{Turn: i})
		s = apply(s, bash(fmt.Sprint(i), fmt.Sprintf("git show build-%d", i), true, "exit 0", 0, "").events()...)
	}
	return s
}

func TestTranscriptGroupsCommands(t *testing.T) {
	s := commandSequence(5)
	c := render.NewCache(render.Amber)
	draw := func() string {
		out, _ := render.Screen(s, c, render.Frame{Width: 86, Height: 36, Composer: "λ ", ComposerHeight: 1})
		return plainScreen(out)
	}
	compact := draw()
	assert.Contains(t, compact, "  ▸ Ran 5 commands")
	assert.NotContains(t, compact, "git show")
	s = apply(s, state.ToggleDetails{})
	details := draw()
	assert.NotContains(t, details, "Ran 5 commands")
	for i := 1; i <= 5; i++ {
		assert.Contains(t, details, fmt.Sprintf("git show build-%d", i))
	}
	s = apply(s, state.ToggleDetails{})
	assert.Equal(t, compact, draw())
}

func TestTranscriptGroupsComputerUse(t *testing.T) {
	s := commandSequence(2)
	draw := func() string { return plainScreen(galleryScreen(s, render.Amber)) }
	inspect := call{id: "read", name: "computer_use", args: `{"action":"inspect","app":"Vivaldi"}`, ok: true}
	drag := call{id: "pan", name: "computer_use", args: `{"action":"drag","app":"Vivaldi"}`, ok: true}
	s = apply(s, inspect.events()...)
	s = apply(s, core.TurnStarted{Turn: 4})
	s = apply(s, drag.events()[:2]...)
	assert.Contains(t, draw(), "2 commands · 1 Computer Use call ·")
	assert.Contains(t, draw(), "drag")
	s = apply(s, drag.events()[2:]...)
	s = apply(s, call{id: "bad", name: "computer_use", args: `{"action":"scroll"}`, detail: "failed"}.events()...)
	closed := draw()
	const summary = "2 commands · 3 Computer Use calls · 1 failed"
	assert.Contains(t, closed, "▸ "+summary)
	assert.NotContains(t, closed, "Vivaldi")
	assert.NotContains(t, closed, "scroll")
	s = apply(s, state.ToggleToolGroup{Key: "call:1", Below: 6})
	open := draw()
	assert.Contains(t, open, "▾ "+summary)
	assert.Contains(t, open, "inspect")
	assert.Contains(t, open, "drag")
	assert.Contains(t, open, "scroll")
	s.NoToolGroups = true
	assert.NotContains(t, draw(), summary)
	assert.Contains(t, draw(), "drag")
}

func TestTranscriptGroupsEdits(t *testing.T) {
	s := spacedRun(t)
	s.NoToolGroups = false
	draw := func() string { return plainScreen(galleryScreen(s, render.Amber)) }
	closed := draw()
	const summary = "4 commands · 1 edit (+20 -0)"
	require.Contains(t, closed, "  ▸ "+summary, "the edit joins the commands on either side")
	assert.NotContains(t, closed, "notes.md")
	s = apply(s, state.ToggleToolGroup{Key: "call:r1", Below: 40})
	open := draw()
	assert.Contains(t, open, "  ▾ "+summary)
	assert.Contains(t, open, "Added notes.md (+20 -0)")
	assert.Contains(t, open, "line 1")
	assert.Contains(t, open, "… +8 lines", "an edit in a group shows the start of its diff")
	assert.Less(t, strings.Index(open, "go vet"), strings.Index(open, "notes.md"))
	assert.Less(t, strings.Index(open, "notes.md"), strings.Index(open, "go test"))
}

func TestTranscriptGroupExpansionIsLocal(t *testing.T) {
	start := base()
	start.NoEditGroups = true
	s := spacedRunFrom(t, start)
	s.NoToolGroups = false
	draw := func() string { return plainScreen(galleryScreen(s, render.Amber)) }
	closed := draw()
	require.Equal(t, 2, strings.Count(closed, "▸ Ran 2 commands"))
	require.Contains(t, closed, "▸ Added notes.md")
	var key string
	for i := range s.Items {
		if len(s.Items[i].Diff) > 0 {
			key = s.Items[i].Key
		}
	}
	require.NotEmpty(t, key)
	s = apply(s, state.ToggleToolGroup{Key: key, Below: 40})
	open := draw()
	assert.Contains(t, open, "▾ Added notes.md")
	assert.Contains(t, open, "line 20")
	assert.NotContains(t, open, "more lines")
	assert.Equal(t, 2, strings.Count(open, "▸ Ran 2 commands"))
	s = apply(s, state.ToggleDetails{})
	details := draw()
	assert.Contains(t, details, "line 20")
	assert.Contains(t, details, "go build ./...")
	assert.NotContains(t, details, "Ran 2 commands")
	s = apply(s, state.ToggleDetails{})
	assert.Equal(t, open, draw())
}

func TestTranscriptDetailsRetainLongCommands(t *testing.T) {
	s := base()
	commands := []string{"git show " + strings.Repeat("a", 120) + " -- last.go", "cat <<'EOF'\n  keep spaces\nEOF\nprintf 'done'"}
	for i, cmd := range commands {
		s = apply(s, bash(fmt.Sprint(i), cmd, true, "exit 0", 0, "").events()...)
	}
	s = apply(s, state.ToggleDetails{})
	c := render.NewCache(render.Amber)
	for _, w := range []int{44, 82, 130} {
		out, _ := render.Screen(s, c, render.Frame{Width: w, Height: 33, Composer: "λ ", ComposerHeight: 1})
		shown := plainScreen(out)
		assert.Contains(t, shown, "↪")
		for i, command := range commands {
			key := fmt.Sprintf("call:%d", i)
			selected := selecting(s, pos(key, 2, 0), pos(key, 99, w))
			copied, n := render.SelectedText(selected, c, render.Frame{Width: w})
			assert.Equal(t, command, copied)
			assert.Equal(t, strings.Count(command, "\n")+1, n)
		}
		assert.Contains(t, shown, "cat <<'EOF'\n")
		assert.Contains(t, shown, "  keep spaces\n")
		assert.Contains(t, shown, "printf 'done'")
	}
}

func TestTranscriptPinsFirstPromptLine(t *testing.T) {
	s := apply(base(), core.UserMessage{ID: "request", Text: "Track this request\nLeave this line behind"},
		core.AssistantMessage{Text: strings.Repeat("More output\n\n", 18) + "Last row"})
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 54, Height: 14, Composer: "λ ", ComposerHeight: 1}
	out, _ := render.Screen(s, c, f)
	lines := strings.Split(plainScreen(out), "\n")
	require.Equal(t, "λ Track this request", lines[0])
	assert.NotContains(t, out, "Leave this line")
	assert.Contains(t, out, "Last row")
	_, _, ok := c.At(2, 0, false)
	assert.False(t, ok, "the sticky copy must not map to a different transcript row")
	at, _, ok := c.At(2, 1, false)
	require.True(t, ok)
	assert.Equal(t, s.Items[len(s.Items)-1].Key, at.Key)
}
