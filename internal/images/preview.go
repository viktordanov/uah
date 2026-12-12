package images

import (
	"bytes"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"

	"golang.org/x/image/draw"
)

// A preview is an image drawn in the transcript, sized as Codex sizes an
// inline image (codex-rs/tui/src/transcript_image.rs, PreviewKind::Inline):
// at most 768 pixels wide for a wide image (2:1 or wider), 480 for a
// landscape one, 400 for the rest, and 400 high, never larger than the
// image, and never wider than the cells it may take.
const (
	previewWide      = 768
	previewLandscape = 480
	previewPortrait  = 400
	previewHigh      = 400
	// DefaultCellWidth and DefaultCellHeight stand for a cell whose size
	// the terminal does not report, as Codex's (8, 16).
	DefaultCellWidth  = 8
	DefaultCellHeight = 16
)

// Cells is the size of an image's preview: the cells it takes and the
// pixels it is scaled to, for an image w×h pixels, cells cw×ch pixels
// (DefaultCellWidth and DefaultCellHeight for 0), and at most maxCols
// columns. cols is 0 when nothing fits.
func Cells(w, h, cw, ch, maxCols int) (cols, rows, pw, ph int) {
	cw, ch = cellOr(cw, ch)
	if w <= 0 || h <= 0 || maxCols <= 0 {
		return 0, 0, 0, 0
	}
	maxW := previewPortrait
	switch ratio := float64(w) / float64(h); {
	case ratio >= 2:
		maxW = previewWide
	case ratio >= 1.01:
		maxW = previewLandscape
	}
	maxW = min(maxW, maxCols*cw)
	scale := min(1, float64(maxW)/float64(w), float64(previewHigh)/float64(h))
	pw = max(1, int(math.Round(float64(w)*scale)))
	ph = max(1, int(math.Round(float64(h)*scale)))

	return (pw + cw - 1) / cw, (ph + ch - 1) / ch, pw, ph
}

// Preview reads a stored image and draws it as its preview: scaled to
// pw×ph (from Cells) at the top left of a transparent canvas of whole
// cells, cols×rows cells cw×ch pixels, since a terminal stretches an image
// to the cells it is placed in.
func (s Store) Preview(ref string, pw, ph, cols, rows, cw, ch int) (image.Image, error) {
	src, err := s.decode(ref)
	if err != nil {
		return nil, err
	}
	cw, ch = cellOr(cw, ch)
	canvas := image.NewNRGBA(image.Rect(0, 0, max(cols*cw, pw), max(rows*ch, ph)))
	draw.CatmullRom.Scale(canvas, image.Rect(0, 0, pw, ph), src, src.Bounds(), draw.Src, nil)

	return canvas, nil
}

// decode reads and decodes a stored image.
func (s Store) decode(ref string) (image.Image, error) {
	if !refRE.MatchString(ref) {
		return nil, fmt.Errorf("invalid image reference %q", ref)
	}
	data, err := os.ReadFile(filepath.Join(s.Dir, ref))
	if err != nil {
		return nil, fmt.Errorf("failed to read the image: %w", err)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode the image: %w", err)
	}

	return src, nil
}

// minCellSide is the smallest cell side taken as reported; a smaller one,
// or none, is the default cell.
const minCellSide = 4

// cellOr is the cell's size, or the default for a size not reported.
func cellOr(cw, ch int) (int, int) {
	if cw < minCellSide || ch < minCellSide {
		return DefaultCellWidth, DefaultCellHeight
	}

	return cw, ch
}
