package term

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

// imageFrames are uah's frames with your message's image shown: an answer
// streams in under it and pushes it up and off the window, then the
// window scrolls back over it a line at a time and by pages, so the
// image's rows move with the scroll region, come in at either edge, and
// show cut.
func imageFrames() [][]string {
	const ref = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.png"
	raw := images.Join("look at [Image #1]", []images.Image{{Label: "[Image #1]", Ref: ref, Width: 1280, Height: 800}})
	s := apply(base(), state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: 0xc100},
		core.UserMessage{ID: "u1", Text: raw}, state.ImageShown{Ref: ref, ID: 0xc100, Cols: 48, Rows: 15},
		core.RunStarted{At: t0, RunID: "r1"}, core.TurnStarted{At: t0, Turn: 1})
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: fw, Height: fh, Composer: "λ ", ComposerHeight: 1}
	var frames [][]string
	draw := func() {
		out, _ := render.Screen(s, c, f)
		frames = append(frames, strings.Split(out, "\n"))
	}
	draw()
	for i, p := range pieces(60) {
		s = apply(s, engine.TextDelta{At: t0.Add(time.Duration(i) * 50 * time.Millisecond), ItemID: "msg", Text: p, Final: true})
		draw()
	}
	for _, d := range []int{1, 1, 1, 5, 22, 22, 22, 1, 1, -1, -1, -22, -22, -22, -3, 7, -1} {
		s = apply(s, state.ScrollBy{Lines: d})
		draw()
	}

	return frames
}

// The image's placeholder cells are text to the line renderer: whatever
// it moves, cuts, or writes again, every cell the terminal ends with is
// the frame's, with its row and column marks and the ID's colour.
func TestScreenMatchesImageFrames(t *testing.T) {
	frames := imageFrames()
	shown := 0
	for _, f := range frames {
		for _, l := range f {
			if strings.ContainsRune(l, kitty.Placeholder) {
				shown++
			}
		}
	}
	require.Positive(t, shown, "the frames show the image")
	play(t, fw, fh, frames, func(int) *Cursor { return streamCursor })
}

// The emulator's cells hold a placeholder with both its marks, in the
// ID's colour, after each of the renderer's scrolls.
func TestScreenKeepsPlaceholderCells(t *testing.T) {
	s, vt := NewScreen(fw, fh), newVTTerm(fw, fh)
	checked := 0
	for _, f := range imageFrames() {
		vt.write(s.Frame(f, streamCursor))
		for y, l := range f {
			if !strings.ContainsRune(l, kitty.Placeholder) {
				continue
			}
			cell := vt.em.CellAt(2, y)
			require.NotNil(t, cell)
			r := []rune(cell.Content)
			require.Len(t, r, 3, "row %d: %q", y, cell.Content)
			assert.Equal(t, kitty.Placeholder, r[0])
			assert.Equal(t, kitty.Diacritic(0), r[2], "the image's first column")
			red, green, blue, _ := cell.Style.Fg.RGBA()
			assert.Equal(t, [3]uint32{0, 0xc1, 0}, [3]uint32{red >> 8, green >> 8, blue >> 8}, "the ID 0xc100 as a colour")
			checked++
		}
	}
	assert.Positive(t, checked)
}
