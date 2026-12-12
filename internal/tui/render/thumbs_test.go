package render_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/render"
	"github.com/viktordanov/uah/internal/tui/state"
)

func attached(c string, n int) images.Image {
	return images.Image{Label: images.Label(n), Ref: strings.Repeat(c, 64) + ".png", Width: 40, Height: 30}
}

// thumbScreen draws the screen with draft in the composer.
func thumbScreen(s state.State, draft string, w int) ([]string, int) {
	out, row := render.Screen(s, render.NewCache(render.Amber), render.Frame{
		Width: w, Height: 24, Composer: "λ " + draft, ComposerHeight: 1, Draft: draft,
	})

	return strings.Split(out, "\n"), row
}

// tileRow is row r of a shown 6x3 tile with the test ID 0x123456.
func tileRow(r int) string { return placeholderRow(r, images.ThumbCols) }

// The draft's images show above it, in the order the draft names them,
// three rows of tiles and a band row; one the terminal does not have yet
// shows its label.
func TestThumbnailsAboveTheDraft(t *testing.T) {
	s := apply(base(), state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: imgID},
		state.ImageAttached{Image: attached("a", 0)}, state.ImageAttached{Image: attached("b", 0)},
		state.ImageShown{Ref: attached("a", 0).Ref, Thumb: true, ID: imgID, Cols: 6, Rows: 3, CellWidth: 10, CellHeight: 20})
	draft := "[Image #2] then [Image #1]"
	lines, row := thumbScreen(s, draft, 80)
	require.Positive(t, row)
	assert.Equal(t, "λ "+draft, strings.TrimSpace(ansi.Strip(lines[row])))
	assert.Empty(t, strings.TrimSpace(ansi.Strip(lines[row-1])), "a band row between the tiles and the draft")
	for r := range images.ThumbRows {
		line := lines[row-4+r]
		assert.Equal(t, 80, ansi.StringWidth(line), "a band row")
		at := strings.Index(line, tileRow(r))
		require.Positive(t, at, "row %d: image 1's tile: %q", r, line)
		assert.Equal(t, 2+images.ThumbCols+1, ansi.StringWidth(line[:at]), "after the indent and image 2's tile")
	}
	assert.Equal(t, "[Image", strings.TrimSpace(ansi.Strip(lines[row-4]))[:6], "image 2 is not shown yet: its label")
	assert.Contains(t, ansi.Strip(lines[row-3]), "#2]")
}

// Tiles that do not fit are counted; without graphics, or images, there
// is no strip.
func TestThumbnailsCountWhatDoesNotFit(t *testing.T) {
	s := apply(base(), state.GraphicsReported{Base: imgID},
		state.ImageAttached{Image: attached("a", 0)}, state.ImageAttached{Image: attached("b", 0)}, state.ImageAttached{Image: attached("c", 0)})
	draft := "[Image #1][Image #2][Image #3]"
	lines, row := thumbScreen(s, draft, 20)
	assert.True(t, strings.HasSuffix(strings.TrimRight(ansi.Strip(lines[row-4]), " "), "+1"), "two tiles fit 20 cells: %q", ansi.Strip(lines[row-4]))

	lines, row = thumbScreen(s, "[Image #1] only", 80)
	assert.NotContains(t, ansi.Strip(lines[row-4]), "+", "the draft names one")

	plain := apply(base(), state.ImageAttached{Image: attached("a", 0)})
	lines, row = thumbScreen(plain, "[Image #1]", 80)
	assert.Empty(t, strings.TrimSpace(ansi.Strip(lines[row-1])))
	assert.Equal(t, "", lines[row-2], "only the band row above the composer, as before")
}

// The questions' panel makes room for the draft's images: four rows
// taller, the screen with the strip is the screen without it, the strip
// aside, so the panel shortens as on a screen four rows shorter.
func TestThumbnailsLeaveTheQuestionsRoom(t *testing.T) {
	without := apply(previewing(t), state.GraphicsReported{Base: imgID})
	with := apply(previewing(t), state.GraphicsReported{Base: imgID}, state.ImageAttached{Image: attached("a", 0)})
	draw := func(s state.State, h int) ([]string, int) {
		out, row := render.Screen(s, render.NewCache(render.Amber), render.Frame{
			Width: 70, Height: h, Composer: "λ [Image #1]", ComposerHeight: 1, Draft: "[Image #1]",
		})

		return strings.Split(ansi.Strip(out), "\n"), row
	}
	for h := 20; h <= 34; h++ {
		plain, _ := draw(without, h)
		strip, row := draw(with, h+4)
		require.Positive(t, row)
		assert.Contains(t, strip[row-4], "[Image", "height %d: the tile's label", h)
		strip = append(strip[:row-4:row-4], strip[row:]...)
		assert.Equal(t, plain, strip, "height %d", h)
	}
}

// Inside an agent's view the composer is the session's, and so are its
// images' thumbnails.
func TestThumbnailsInTheAgentView(t *testing.T) {
	s := apply(viewing(), state.GraphicsReported{Base: imgID}, state.ImageAttached{Image: attached("a", 0)},
		state.ImageShown{Ref: attached("a", 0).Ref, Thumb: true, ID: imgID, Cols: 6, Rows: 3})
	out, _ := render.Screen(s, render.NewCache(render.Amber), render.Frame{
		Width: 80, Height: 30, Composer: "λ [Image #1]", ComposerHeight: 1, Draft: "[Image #1]",
	})
	assert.Contains(t, out, tileRow(0))
}
