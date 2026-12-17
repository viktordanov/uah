package render_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

// The session can take another frame (or several) to send Idle. The timing
// line should take the working line's place on the very first such frame.
func TestFinishKeepsAnswerStill(t *testing.T) {
	for _, status := range []core.Status{core.StatusOK, core.StatusInterrupted, core.StatusFailed} {
		for _, height := range []int{14, 42} {
			t.Run(fmt.Sprintf("%s/%d", status, height), func(t *testing.T) {
				c := render.NewCache(render.Amber)
				f := render.Frame{Width: 79, Height: height, Composer: "λ next", ComposerHeight: 1, Draft: "next"}
				s := base()
				frame := func(events ...any) []string {
					s = apply(s, events...)
					raw, _ := render.Screen(s, c, f)
					return strings.Split(ansi.Strip(raw), "\n")
				}
				at := func(lines []string, text string) int {
					t.Helper()
					for i, l := range lines {
						if strings.Contains(l, text) {
							return i
						}
					}
					t.Fatalf("no %q in %s", text, strings.Join(lines, "\n"))

					return -1
				}
				message := session.InputQueued{At: t0, Input: core.UserInput{ID: "ask", Text: "Check it."}}
				at(frame(message, session.InputSent{At: t0, IDs: []string{"ask"}}), "Starting")
				text := "The fix is ready.\n\nIt passed all five checks."
				streamed := frame(
					core.RunStarted{At: t0, RunID: "r"}, core.UserMessage{At: t0, ID: "ask"},
					core.TurnStarted{At: t0, Turn: 1}, engine.TextDelta{At: t0, ItemID: "answer", Text: text, Final: true},
				)
				row, activity, composer := at(streamed, "five checks"), at(streamed, "Writing"), at(streamed, "λ next")
				last := frame(core.ModelResponded{At: t0, Turn: 1}, core.AssistantMessage{At: t0, Text: text, Final: true})
				assert.Equal(t, row, at(last, "five checks"))
				finish := frame(core.RunFinished{At: t0.Add(9 * time.Second), Result: core.Result{
					Request: core.Request{RunID: "r"}, StartedAt: t0, Wall: 9 * time.Second, Status: status,
				}})
				require.True(t, s.Busy, "input is still busy until Idle")
				for _, got := range [][]string{finish, frame(state.Tick{Now: t0.Add(10 * time.Second)}), frame(session.Idle{At: t0.Add(11 * time.Second)})} {
					assert.NotContains(t, strings.Join(got, "\n"), "Starting")
					assert.Equal(t, row, at(got, "five checks"))
					assert.Equal(t, activity, at(got, "worked 9s"))
					assert.Equal(t, composer, at(got, "λ next"))
				}
				at(frame(session.InputQueued{At: t0, Input: core.UserInput{ID: "next", Text: "Next"}}), "Starting")
			})
		}
	}
}

func TestLiveCommandsStayInline(t *testing.T) {
	s := commandSequence(4)
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 84, Height: 20, Composer: "λ ", ComposerHeight: 1}
	draw := func(events ...any) string {
		s = apply(s, events...)
		out, _ := render.Screen(s, c, f)
		return plainScreen(out)
	}
	where := func(screen, text string) int {
		t.Helper()
		before, _, found := strings.Cut(screen, text)
		require.True(t, found, "missing %q in %s", text, screen)

		return strings.Count(before, "\n")
	}
	before := draw()
	marker := "check the recent builds."
	row := where(before, marker)
	group := where(before, "▸ Ran 4 commands")
	start := func(id, label string) string {
		return draw(core.ToolCalled{At: t0, CallID: id, Name: "Bash", Label: label},
			core.ToolStarted{At: t0, CallID: id})
	}
	finish := func(id string) string {
		return draw(core.ToolFinished{At: t0, CallID: id, Name: "Bash", OK: true, Detail: "exit 0"})
	}
	one := start("a", "go test ./...")
	assert.Equal(t, group, where(one, "go test ./..."))
	assert.Contains(t, one, "▸ Ran 4 commands · ")
	two := start("b", "go vet ./...")
	assert.Contains(t, two, "go test ./... +1")
	assert.NotContains(t, two, "go vet")
	three := start("c", "go build ./...")
	assert.Contains(t, three, "go test ./... +2")
	tick := draw(state.Tick{Now: t0.Add(100 * time.Millisecond)})
	assert.NotEqual(t, strings.Split(three, "\n")[group], strings.Split(tick, "\n")[group], "spinner on a completed header keeps ticking")
	second := finish("b")
	assert.Contains(t, second, "▸ Ran 5 commands · ")
	assert.Contains(t, second, "go test ./... +1")
	first := finish("a")
	assert.Contains(t, first, "▸ Ran 6 commands · ")
	assert.Equal(t, group, where(first, "go build ./..."))
	assert.NotContains(t, first, "+1")
	done := finish("c")
	assert.Equal(t, group, where(done, "▸ Ran 7 commands"))
	assert.NotContains(t, done, "go build")
	for _, screen := range []string{one, two, three, tick, second, first, done} {
		assert.Equal(t, row, where(screen, marker), "%s", screen)
	}
}

func TestInlinePreservesParallelCount(t *testing.T) {
	s := commandSequence(1)
	for _, id := range []string{"a", "b", "c"} {
		s = apply(s, core.ToolCalled{At: t0, CallID: id, Name: "Bash", Label: "go test ./" + strings.Repeat("long", 40) + id},
			core.ToolStarted{At: t0, CallID: id})
	}
	c := render.NewCache(render.Amber)
	for _, w := range []int{24, 44, 80} {
		out, _ := render.Screen(s, c, render.Frame{Width: w, Height: 20, Composer: "λ ", ComposerHeight: 1})
		plain := plainScreen(out)
		require.Contains(t, plain, "… +2")
		assert.Equal(t, 1, strings.Count(plain, "go test"))
	}
	s.NoToolGroups = true
	flat := plainScreen(galleryScreen(s, render.Amber))
	assert.Equal(t, 3, strings.Count(flat, "go test"))
	assert.NotContains(t, flat, "+2")
}

func TestFinishBeforeQueuedRun(t *testing.T) {
	s := apply(base(), core.RunStarted{At: t0, RunID: "first"},
		session.InputQueued{At: t0, Input: core.UserInput{ID: "next", Text: "Another check"}},
		core.RunFinished{At: t0, Result: core.Result{Request: core.Request{RunID: "first"}, Status: core.StatusOK}})
	assert.NotContains(t, screen(s, ""), "Starting")
	s = apply(s, session.InputSent{At: t0, IDs: []string{"next"}})
	assert.Contains(t, screen(s, ""), "Starting")
	s = apply(s, core.RunStarted{At: t0, RunID: "next"})
	assert.Contains(t, screen(s, ""), "Working")
}
