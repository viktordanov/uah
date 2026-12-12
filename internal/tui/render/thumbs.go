package render

import (
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
)

// The composer's thumbnails: in a terminal that draws images, the images
// attached to the draft show above it as tiles of images.ThumbCols ×
// images.ThumbRows cells, one cell apart, in the order their [Image #N]
// stand in the draft, with a band row between them and the draft, as
// Codex's strip (codex-rs/tui/src/transcript_image/composer.rs). A tile
// the terminal does not have yet shows its label; the tiles that do not
// fit the width are counted, "+2".

// thumbGap is the cells between two tiles.
const thumbGap = 1

// draftThumbs are the strip of the draft's images, or nil while an
// approval or the questions show: their panel needs the rows, and its
// details must not be cut for the strip.
func (st *Styles) draftThumbs(s state.State, f Frame) []string {
	if panelShown(s) {
		return nil
	}

	return st.thumbLines(s.Attached, f.Draft, f.Width)
}

// thumbLines are the composer's thumbnail rows and the band row under
// them, for the images attached to the draft whose labels it still has;
// nil when there are none, or the terminal draws no images.
func (st *Styles) thumbLines(attached []images.Image, draft string, w int) []string {
	if !st.graphics.On || len(attached) == 0 {
		return nil
	}
	type tile struct {
		img images.Image
		at  int
	}
	var tiles []tile
	for _, img := range attached {
		if at := strings.Index(draft, img.Label); at >= 0 {
			tiles = append(tiles, tile{img, at})
		}
	}
	if len(tiles) == 0 {
		return nil
	}
	slices.SortStableFunc(tiles, func(a, b tile) int { return a.at - b.at })
	room := w - len(imageIndent) - 1
	visible, hidden := visibleThumbs(room, len(tiles))
	if visible == 0 && hidden == 0 {
		return nil
	}
	rows := make([]strings.Builder, images.ThumbRows)
	for _, t := range tiles[:visible] {
		shown, ok := st.graphics.Thumb(t.img.Ref)
		label := strings.Split(ansi.Wordwrap(t.img.Label, images.ThumbCols, ""), "\n")
		for r := range rows {
			switch {
			case ok:
				rows[r].WriteString(placeholderRow(shown.ID, r, images.ThumbCols))
			case r < len(label):
				rows[r].WriteString(st.dim.Render(label[r]) + strings.Repeat(" ", max(images.ThumbCols-ansi.StringWidth(label[r]), 0)))
			default:
				rows[r].WriteString(strings.Repeat(" ", images.ThumbCols))
			}
			rows[r].WriteString(strings.Repeat(" ", thumbGap))
		}
	}
	if hidden > 0 {
		rows[0].WriteString(st.dim.Render("+" + strconv.Itoa(hidden)))
	}
	out := make([]string, 0, images.ThumbRows+1)
	for r := range rows {
		out = append(out, st.band(imageIndent+rows[r].String(), w))
	}

	return append(out, st.band("", w))
}

// visibleThumbs is how many of n tiles fit in room cells, with the badge
// that counts the rest, and how many are hidden, as Codex's
// visible_thumbnails. Without room for a tile, only the badge shows, if
// it fits.
func visibleThumbs(room, n int) (visible, hidden int) {
	step := images.ThumbCols + thumbGap
	visible = min(max((room+thumbGap)/step, 0), n)
	for visible > 0 && visible < n && visible*step+len("+"+strconv.Itoa(n-visible)) > room {
		visible--
	}
	hidden = n - visible
	if visible == 0 && len("+"+strconv.Itoa(hidden)) > room {
		return 0, 0
	}

	return visible, hidden
}
