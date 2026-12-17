package render

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/tui/state"
)

// Walk every scroll position. A pinned prompt must never cost a row at
// the bottom or move the anchor, and the original must replace it exactly
// as its first text line re-enters the window.
func TestPromptPinFollowsScroll(t *testing.T) {
	s := longTranscript(6)
	a, b := NewCache(Amber), NewCache(Amber)
	f := Frame{Width: 58, Height: 15, Composer: "λ ", ComposerHeight: 1}
	seen := map[string]bool{}
	for step := 0; step < 200; step++ {
		s.NoPromptPin = true
		Screen(s, a, f)
		s.NoPromptPin = false
		Screen(s, b, f)
		require.Equal(t, a.rows[1:], b.rows[1:])
		require.Equal(t, a.window[1:], b.window[1:])
		require.Equal(t, a.bottom, b.bottom)
		require.Equal(t, a.scrolled, b.scrolled)
		ref := a.rows[0]
		if b.rows[0].Key == "" {
			i := s.Order(ref.Key)
			require.GreaterOrEqual(t, i, 0)
			var want string
			for ; i >= 0; i-- {
				if s.Items[i].Kind == state.KindUser {
					want = "λ " + s.Items[i].Text
					break
				}
			}
			require.NotEmpty(t, want)
			require.Equal(t, want, strings.TrimSpace(ansi.Strip(b.window[0])))
			require.Equal(t, 1, strings.Count(ansi.Strip(strings.Join(b.window, "\n")), want))
			seen[want] = true
			at, _, ok := b.At(0, 0, true)
			require.True(t, ok)
			assert.Equal(t, b.rows[1], at)
		} else {
			require.Equal(t, a.rows[0], b.rows[0])
			require.Equal(t, a.window[0], b.window[0])
		}
		if b.MaxScroll() >= 0 {
			break
		}
		s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
		Screen(s, b, f)
		s, _ = state.Reduce(s, state.Anchored{At: b.bottom, Scroll: b.scrolled, Width: f.Width, Height: f.Height, Tail: b.anchorTail})
	}
	require.True(t, b.MaxScroll() >= 0)
	for n := 1; n <= 6; n++ {
		assert.True(t, seen[fmt.Sprintf("λ message %d", n)], "prompt %d", n)
	}
}

func TestPromptPinOnWrappedUserMessage(t *testing.T) {
	s := state.New(time.Time{})
	s, _ = state.Reduce(s, core.UserMessage{ID: "wide", Text: "世界からこんにちは世界からこんにちは\n" + strings.Repeat("next line\n", 18)})
	c := NewCache(Amber)
	for _, w := range []int{20, 29, 60} {
		Screen(s, c, Frame{Width: w, Height: 11, ComposerHeight: 1})
		line := ansi.Strip(c.window[0])
		assert.True(t, strings.HasPrefix(line, "λ 世界"))
		assert.Equal(t, w, ansi.StringWidth(line))
		assert.Equal(t, w < 36, strings.Contains(line, "…"))
		assert.NotContains(t, line, "next line")
	}
	Screen(s, c, Frame{Width: 22, Height: 7, ComposerHeight: 1})
	require.NotEmpty(t, c.rows)
	assert.Equal(t, "msg:wide", c.rows[0].Key, "no pin for a two-line viewport")
}
