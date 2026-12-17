package render_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

// TestStreamedAnswer: an answer the model is still writing is drawn as the
// final answer is, markdown and all, and the status line says the model
// is writing.
func TestStreamedAnswer(t *testing.T) {
	// A state shares its transcript with the states reduced from it, so
	// each case starts from its own.
	live := func() state.State {
		return apply(base(), core.RunStarted{At: t0, RunID: "r1"}, core.TurnStarted{At: t0, Turn: 1})
	}
	text := "The **fix** is in:\n\n```go\nreturn nil"
	streaming := apply(live(), engine.TextDelta{At: t0, ItemID: "msg", Text: text[:10], Final: true}, engine.TextDelta{At: t0, ItemID: "msg", Text: text[10:]}, state.Tick{Now: t0})
	final := apply(live(), core.AssistantMessage{At: t0, Turn: 1, Text: text, Final: true}, state.Tick{Now: t0})

	got := screen(streaming, "")
	assert.Contains(t, got, "The fix is in:", "markdown, drawn while it streams")
	assert.Contains(t, got, "return nil", "an open code block shows its lines so far")
	assert.Contains(t, got, "Writing")
	assert.NotContains(t, got, "Thinking")
	assert.Equal(t, screen(apply(final, state.ToggleDetails{}), ""), screen(apply(streaming, state.ToggleDetails{}), ""), "the detailed view draws them alike")

	thinking := apply(live(), engine.ReasoningDelta{At: t0, ItemID: "rs", Text: "Considering"}, state.Tick{Now: t0})
	assert.Contains(t, screen(thinking, ""), "Thinking", "reasoning is not writing the answer")

	early := apply(base(), core.RunStarted{At: t0, RunID: "r1"}, engine.TextDelta{At: t0, ItemID: "msg", Text: "The fix", Final: true}, state.Tick{Now: t0})
	assert.Contains(t, screen(early, ""), "Writing", "text that streams before the runner's turn event")
}

// A selection survives the transition from preview rows to syntax colors.
// The final message may end at EOF without a closing fence.
func TestStreamedCodeSelection(t *testing.T) {
	for _, details := range []bool{false, true} {
		s := apply(base(), core.RunStarted{At: t0, RunID: "r1"}, core.TurnStarted{At: t0, Turn: 1})
		if details {
			s = apply(s, state.ToggleDetails{})
		}
		c, f := render.NewCache(render.Amber), render.Frame{Width: 40, Height: 40}
		code := "var text = `line one\n" + strings.Repeat("x", 36) + "界  line two`"
		src := "Result.\n\n~~~go\n" + code
		for _, chunk := range []string{src[:23], src[23:38], src[38:]} {
			s = apply(s, engine.TextDelta{At: t0, ItemID: "message", Text: chunk, Final: true})
			render.Screen(s, c, f)
		}
		var start state.TextPos
		for y := range f.Height {
			at, line, ok := c.At(0, y, false)
			if ok && strings.Contains(line, "var text") {
				start = at
				break
			}
		}
		require.NotEmpty(t, start.Key)
		s = selecting(s, start, pos(start.Key, 99, 99))
		before, lines := render.SelectedText(s, c, f)
		assert.Equal(t, code, before)
		assert.Equal(t, 2, lines)
		live, _ := render.Screen(s, c, f)
		assert.Contains(t, ansi.Strip(live), "↪")
		s = apply(s, core.AssistantMessage{At: t0, Turn: 1, Text: src, Final: true})
		finished, _ := render.Screen(s, c, f)
		fresh, _ := render.Screen(s, render.NewCache(render.Amber), f)
		assert.Equal(t, fresh, finished, "the preview gives way to the canonical final frame")
		after, lines := render.SelectedText(s, c, f)
		assert.Equal(t, before, after)
		assert.Equal(t, 2, lines)
	}
}
