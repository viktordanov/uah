package images_test

import (
	"image"
	"image/color"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/images"
)

// A preview is sized as Codex sizes an inline image: 768, 480, or 400
// pixels wide by the image's shape, 400 high, never larger than the image
// nor wider than the cells it may take, in whole cells.
func TestCells(t *testing.T) {
	cases := []struct {
		name                  string
		w, h, cw, ch, maxCols int
		cols, rows, pw, ph    int
	}{
		{"small, as it is", 100, 50, 10, 20, 80, 10, 3, 100, 50},
		{"landscape to 480", 1280, 800, 10, 20, 80, 48, 15, 480, 300},
		{"wide to 768", 2000, 500, 10, 20, 200, 77, 10, 768, 192},
		{"portrait to 400 high", 600, 1200, 10, 20, 80, 20, 20, 200, 400},
		{"square to 400", 1000, 1000, 10, 20, 80, 40, 20, 400, 400},
		{"a narrow window", 1280, 800, 10, 20, 20, 20, 7, 200, 125},
		{"retina cells", 1280, 800, 20, 40, 80, 24, 8, 480, 300},
		{"no cell size: 8x16", 1280, 800, 0, 0, 80, 60, 19, 480, 300},
		{"a cell too small to be real", 1280, 800, 1, 1, 80, 60, 19, 480, 300},
		{"no room", 100, 50, 10, 20, 0, 0, 0, 0, 0},
		{"no image", 0, 50, 10, 20, 80, 0, 0, 0, 0},
		{"a line", 4000, 1, 10, 20, 80, 77, 1, 768, 1},
	}
	for _, c := range cases {
		cols, rows, pw, ph := images.Cells(c.w, c.h, c.cw, c.ch, c.maxCols)
		assert.Equal(t, [4]int{c.cols, c.rows, c.pw, c.ph}, [4]int{cols, rows, pw, ph}, c.name)
	}
}

// A preview is the image scaled to its pixels at the top left of a
// transparent canvas of whole cells, since a terminal stretches an image
// to the cells it is placed in.
func TestPreview(t *testing.T) {
	store := images.Store{Dir: t.TempDir()}
	img, err := store.Put(pngOf(t, 1280, 800))
	require.NoError(t, err)
	cols, rows, pw, ph := images.Cells(img.Width, img.Height, 10, 20, 80)
	pic, err := store.Preview(img.Ref, pw, ph, cols, rows, 10, 20)
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 480, 300), pic.Bounds(), "48x15 cells of 10x20")
	assert.Equal(t, uint8(255), color.NRGBAModel.Convert(pic.At(240, 0)).(color.NRGBA).R, "the image's red top row")
	assert.Equal(t, uint8(0), color.NRGBAModel.Convert(pic.At(479, 299)).(color.NRGBA).A, "the test image is clear below its top row")

	cols, rows, pw, ph = images.Cells(img.Width, img.Height, 9, 19, 80)
	pic, err = store.Preview(img.Ref, pw, ph, cols, rows, 9, 19)
	require.NoError(t, err)
	assert.Equal(t, image.Rect(0, 0, 54*9, 16*19), pic.Bounds(), "padded to whole cells")
	assert.Equal(t, uint8(0), color.NRGBAModel.Convert(pic.At(54*9-1, 0)).(color.NRGBA).A, "the padding is transparent")

	_, err = store.Preview("../etc/passwd", 1, 1, 1, 1, 10, 20)
	require.Error(t, err, "only a reference in the store")
	_, err = store.Preview(img.Ref[:60]+"0000.png", 1, 1, 1, 1, 10, 20)
	require.Error(t, err, "a missing file")
}

// A thumbnail is a tile of 6x3 cells, square with 8x16 cells, the image
// fitted and centred inside a one-pixel edge on a clear tile; a tile past
// Codex's 384x160 is drawn at a fraction of the cells' size.
func TestThumbnail(t *testing.T) {
	for _, c := range []struct{ cw, ch, w, h int }{{10, 20, 60, 60}, {8, 16, 48, 48}, {0, 0, 48, 48}, {64, 128, 128, 128}} {
		w, h := images.ThumbSize(c.cw, c.ch)
		assert.Equal(t, [2]int{c.w, c.h}, [2]int{w, h}, "cells %dx%d", c.cw, c.ch)
	}
	store := images.Store{Dir: t.TempDir()}
	img, err := store.Put(pngOf(t, 1280, 800))
	require.NoError(t, err)
	pic, err := store.Thumbnail(img.Ref, 10, 20)
	require.NoError(t, err)
	at := func(x, y int) color.NRGBA { return color.NRGBAModel.Convert(pic.At(x, y)).(color.NRGBA) }
	assert.Equal(t, image.Rect(0, 0, 60, 60), pic.Bounds())
	assert.Equal(t, color.NRGBA{R: 128, G: 128, B: 128, A: 150}, at(0, 0), "the edge")
	assert.Equal(t, color.NRGBA{R: 128, G: 128, B: 128, A: 150}, at(59, 30), "the edge")
	assert.Equal(t, uint8(0), at(30, 5).A, "clear above the image")
	assert.Equal(t, uint8(255), at(30, 12).R, "the image's red top row, 58x36 centred at y 12")
	assert.Equal(t, uint8(0), at(30, 52).A, "clear below")

	_, err = store.Thumbnail("../etc/passwd", 10, 20)
	require.Error(t, err)
}
