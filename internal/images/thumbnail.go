package images

import (
	"image"
	"image/color"

	"golang.org/x/image/draw"
)

// A thumbnail is an image pasted into the composer, drawn above the draft
// as Codex draws it (codex-rs/tui/src/transcript_image/composer.rs): a
// tile of ThumbCols×ThumbRows cells, square with 8×16 cells, with the
// image fitted inside a one-pixel edge. Codex fills the tile with the
// message background; here it is transparent, so the composer's band
// shows through whatever the theme, and the edge is a see-through grey
// that shows on a dark band and a light one.
const (
	ThumbCols = 6
	ThumbRows = 3
	// thumbMaxW and thumbMaxH bound the tile's pixels, as Codex's: a
	// larger tile is drawn at a fraction of the cell's size, which the
	// terminal scales up.
	thumbMaxW = 384
	thumbMaxH = 160
)

// thumbEdge is the tile's edge.
var thumbEdge = color.NRGBA{R: 128, G: 128, B: 128, A: 150}

// ThumbSize is a tile's pixels for cells cw×ch (the default cell for 0).
func ThumbSize(cw, ch int) (w, h int) {
	cw, ch = cellOr(cw, ch)
	w, h = ThumbCols*cw, ThumbRows*ch
	scale := max((w+thumbMaxW-1)/thumbMaxW, (h+thumbMaxH-1)/thumbMaxH, 1)

	return max(w/scale, 3), max(h/scale, 3)
}

// Thumbnail reads a stored image and draws its tile for cells cw×ch: the
// image fitted in the tile inside its edge, centred.
func (s Store) Thumbnail(ref string, cw, ch int) (image.Image, error) {
	src, err := s.decode(ref)
	if err != nil {
		return nil, err
	}
	w, h := ThumbSize(cw, ch)
	tile := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		tile.SetNRGBA(x, 0, thumbEdge)
		tile.SetNRGBA(x, h-1, thumbEdge)
	}
	for y := 1; y < h-1; y++ {
		tile.SetNRGBA(0, y, thumbEdge)
		tile.SetNRGBA(w-1, y, thumbEdge)
	}
	iw, ih := fitIn(src.Bounds().Dx(), src.Bounds().Dy(), w-2, h-2)
	x, y := (w-iw)/2, (h-ih)/2
	draw.CatmullRom.Scale(tile, image.Rect(x, y, x+iw, y+ih), src, src.Bounds(), draw.Over, nil)

	return tile, nil
}

// fitIn is the size of a w×h image scaled to fit inside maxW×maxH, its
// shape kept, at least a pixel each way.
func fitIn(w, h, maxW, maxH int) (int, int) {
	if w <= 0 || h <= 0 {
		return max(maxW, 1), max(maxH, 1)
	}
	if w*maxH > h*maxW { // wider than the box
		return max(maxW, 1), max(h*maxW/w, 1)
	}

	return max(w*maxH/h, 1), max(maxH, 1)
}
