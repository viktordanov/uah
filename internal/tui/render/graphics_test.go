package render_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/rivo/uniseg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

const (
	imgRef = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef.png"
	imgID  = 0x123456
)

// withImage is a session with your message and its image, on a terminal
// that draws images (graphics) or not, and the effects of the message.
func withImage(t *testing.T, graphics bool) (state.State, []state.Effect) {
	t.Helper()
	s := base()
	if graphics {
		s = apply(s, state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: imgID})
	}
	raw := images.Join("look at [Image #1]", []images.Image{{Label: "[Image #1]", Ref: imgRef, Width: 300, Height: 200}})
	s, effects := state.Reduce(s, core.UserMessage{ID: "u1", Text: raw})

	return s, effects
}

func imageScreen(s state.State, w int) []string {
	out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{Width: w, Height: 24, Composer: "λ ", ComposerHeight: 1})

	return strings.Split(out, "\n")
}

// placeholderRow is what row r of the test image, cols wide, holds.
func placeholderRow(r, cols int) string {
	var b strings.Builder
	b.WriteString("\x1b[38;2;18;52;86m") // 0x12, 0x34, 0x56: the ID
	for c := range cols {
		b.WriteRune(kitty.Placeholder)
		b.WriteRune(kitty.Diacritic(r))
		b.WriteRune(kitty.Diacritic(c))
	}

	return b.String() + "\x1b[39m"
}

func imageRows(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.ContainsRune(l, kitty.Placeholder) {
			out = append(out, l)
		}
	}

	return out
}

// Your message's image shows under its text once the terminal has it:
// each row is placeholder cells in the ID's colour, each cell with its
// row and column, on the band after the indent.
func TestImageShowsUnderYourMessage(t *testing.T) {
	s, effects := withImage(t, true)
	require.Equal(t, []state.Effect{state.EffShowImage{
		Image:     state.ImageToShow{Ref: imgRef, ID: imgID, Width: 300, Height: 200},
		CellWidth: 10, CellHeight: 20,
	}}, effects)
	assert.Empty(t, imageRows(imageScreen(s, 100)), "not before the terminal has it")

	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2})
	lines := imageScreen(s, 100)
	rows := imageRows(lines)
	require.Len(t, rows, 2)
	for r, row := range rows {
		assert.Contains(t, row, "  "+placeholderRow(r, 3), "row %d", r)
		assert.Equal(t, 100, ansi.StringWidth(row), "a band row, the window's width")
	}
	plain := screen(s, "")
	assert.Contains(t, plain, "λ look at [Image #1]", "the text keeps its placeholder")
	at := indexOf(lines, rows[0])
	assert.Empty(t, strings.TrimSpace(ansi.Strip(lines[at-1])), "a band row between the text and the image")
	assert.Empty(t, strings.TrimSpace(ansi.Strip(lines[at+2])), "and one after it")
}

// The message selected to go back to keeps its image.
func TestImageOnTheMessageToGoBackTo(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2})
	s.Backtrack = &state.Backtrack{Key: s.Items[0].Key}
	lines := imageScreen(s, 100)
	assert.Contains(t, ansi.Strip(strings.Join(lines, "\n")), "edit from here")
	assert.Len(t, imageRows(lines), 2)
}

// A message drawn again after its image was forgotten and given a new ID
// (another session, then back) names the new ID, also from a cache that
// drew it with the old one.
func TestImageRowsAfterANewID(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 1})
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 100, Height: 24, Composer: "λ ", ComposerHeight: 1}
	before, _ := render.Screen(s, c, f)
	require.Contains(t, before, "\x1b[38;2;18;52;86m")

	raw := images.Join("look at [Image #1]", []images.Image{{Label: "[Image #1]", Ref: imgRef, Width: 300, Height: 200}})
	s = apply(s, session.SessionOpened{At: t0, ID: "sess-2", Engine: "embedded", Settings: s.Settings},
		core.UserMessage{ID: "u1", Text: raw}, state.ImageShown{Ref: imgRef, ID: imgID + 1, Cols: 3, Rows: 1})
	after, _ := render.Screen(s, c, f)
	assert.Contains(t, after, "\x1b[38;2;18;52;87m", "the new ID")
	assert.NotContains(t, after, "\x1b[38;2;18;52;86m")
}

// Text that holds U+10EEEE is not an image row: a copy keeps it.
func TestPlaceholderInTextIsText(t *testing.T) {
	s := apply(base(), core.UserMessage{ID: "u1", Text: "odd " + string(kitty.Placeholder) + " rune"})
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 100, Height: 24, Composer: "λ ", ComposerHeight: 1}
	_, _ = render.Screen(s, c, f)
	s = apply(s,
		state.MousePress{At: state.TextPos{Key: "msg:u1", Line: 0}, When: t0},
		state.MouseDrag{At: state.TextPos{Key: "msg:u1", Line: 3, Col: 50}},
	)
	text, _ := render.SelectedText(s, c, f)
	assert.Equal(t, "odd "+string(kitty.Placeholder)+" rune", text)
}

// A terminal that draws no images keeps today's text placeholder only.
func TestNoImageWithoutGraphics(t *testing.T) {
	s, effects := withImage(t, false)
	assert.Empty(t, effects)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2})
	assert.Empty(t, imageRows(imageScreen(s, 100)))
	assert.Contains(t, screen(s, ""), "λ look at [Image #1]")
}

// An image wider than the window is cut to it, so its row stays in the
// row's width.
func TestImageIsCutToTheWindow(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 30, Rows: 1})
	rows := imageRows(imageScreen(s, 20))
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0], placeholderRow(0, 18))
	assert.Equal(t, 20, ansi.StringWidth(rows[0]))
}

// An image that could not be sent shows nothing; the text stays.
func TestImageNotShown(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2})
	s = apply(s, state.ImageNotShown{Ref: imgRef, ID: imgID, Err: assert.AnError})
	assert.Empty(t, imageRows(imageScreen(s, 100)))
}

// Searching the transcript fades every line but leaves an image's rows as
// they are: their colour is the image's ID.
func TestSearchLeavesImageRows(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2}, state.FindOpen{Query: "look"})
	rows := imageRows(imageScreen(s, 100))
	require.Len(t, rows, 2)
	for r, row := range rows {
		assert.Contains(t, row, placeholderRow(r, 3))
	}
}

// A copy of a selection over your message takes its text, not the image's
// cells nor the band row after them.
func TestCopyLeavesTheImageOut(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2})
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 100, Height: 24, Composer: "λ ", ComposerHeight: 1}
	_, _ = render.Screen(s, c, f)
	s = apply(s,
		state.MousePress{At: state.TextPos{Key: "msg:u1", Line: 0}, When: t0},
		state.MouseDrag{At: state.TextPos{Key: "msg:u1", Line: 6, Col: 50}},
	)
	rows := imageRows(imageScreen(s, 100))
	require.Len(t, rows, 2)
	for r, row := range rows {
		assert.Contains(t, row, placeholderRow(r, 3), "the selection leaves the image's colour")
	}
	text, _ := render.SelectedText(s, c, f)
	assert.Equal(t, "look at [Image #1]", text)
}

// A copy that starts on an image row has the text of the items after it.
func TestCopyFromAnImageRow(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2},
		core.UserMessage{ID: "u2", Text: "and this"})
	c := render.NewCache(render.Amber)
	f := render.Frame{Width: 100, Height: 24, Composer: "λ ", ComposerHeight: 1}
	lines := imageScreen(s, 100)
	row := indexOf(lines, imageRows(lines)[0])
	_, _ = render.Screen(s, c, f)
	at, _, ok := c.At(4, row, false)
	require.True(t, ok)
	require.Equal(t, "msg:u1", at.Key)
	s = apply(s,
		state.MousePress{At: at, When: t0},
		state.MouseDrag{At: state.TextPos{Key: "msg:u2", Line: 2, Col: 50}},
	)
	text, _ := render.SelectedText(s, c, f)
	assert.Contains(t, text, "and this")
}

// A chip drawn over an image row (the new-output pill, a toast) cuts it at
// a cell: every cell left is still a whole placeholder with its row and
// column, in the ID's colour.
func TestNoteOverAnImageRowKeepsWholeCells(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 12, Rows: 1})
	row := imageRows(imageScreen(s, 40))[0]
	st := render.NewStyles(render.Amber)
	for _, line := range []string{st.Note(row, "new", 5), ansi.Cut(row, 3, 9), ansi.TruncateLeft(row, 6, "")} {
		cells := 0
		g := uniseg.NewGraphemes(ansi.Strip(line))
		for g.Next() {
			r := g.Runes()
			if r[0] != kitty.Placeholder {
				continue
			}
			cells++
			require.Len(t, r, 3, "a placeholder with its row and column: %q", line)
		}
		assert.Positive(t, cells)
		if !strings.HasPrefix(ansi.Strip(line), string(kitty.Placeholder)) {
			continue
		}
		assert.Contains(t, line, "\x1b[38;2;18;52;86m", "the ID's colour in force")
	}
}

func indexOf(lines []string, s string) int {
	for i, l := range lines {
		if l == s {
			return i
		}
	}

	return -1
}

// An agent's view shows its own message's image as text, even when the
// session's message shows the same image.
func TestAgentViewLeavesTheSessionsImages(t *testing.T) {
	s, _ := withImage(t, true)
	s = apply(s, state.ImageShown{Ref: imgRef, ID: imgID, Cols: 3, Rows: 2})
	require.Len(t, imageRows(imageScreen(s, 60)), 2, "the session's message shows it")

	raw := images.Join("same one [Image #1]", []images.Image{{Label: "[Image #1]", Ref: imgRef, Width: 300, Height: 200}})
	s = apply(s, engine.AgentUpdated{At: t0, ID: "a1", Nickname: "Ada", State: engine.AgentRunning, Started: t0})
	s = apply(s, state.AgentViewOpened{ID: "a1", Nickname: "Ada", Events: []core.Event{
		session.SessionOpened{At: t0, ID: "a1", Settings: session.Settings{Provider: "openai", Model: "gpt-6-luna", Workspace: "/w"}},
		core.UserMessage{At: t0, ID: "m1", Text: raw},
	}})
	out := strings.Join(imageScreen(s, 60), "\n")
	assert.Contains(t, ansi.Strip(out), "same one [Image #1]")
	assert.NotContains(t, out, string(kitty.Placeholder))
}
