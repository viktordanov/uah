package bubble

import (
	"errors"
	"math/rand/v2"
	"strings"

	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// Images in the transcript: term reports a terminal that draws kitty's
// Unicode placeholders (term.GraphicsMsg), the reducer gives each image of
// your messages an ID and asks for it (state.EffShowImages), and the shell
// reads it from the store, scales it to its preview, and sends it to the
// terminal as a virtual placement (term.PutImage), one image at a time and
// off the update loop. The renderer then draws its placeholder cells.

// imageMargin is the cells of a row an image leaves free: the band's
// indent before it and as many after it.
const imageMargin = 4

// errNoStore is an image to show without an image store.
var errNoStore = errors.New("no image store")

// imageSentMsg is one image sent to the terminal, or not; the images after
// it follow.
type imageSentMsg struct {
	result any // state.ImageShown or state.ImageNotShown
	rest   state.EffShowImages
}

// onSize takes the window's new size; a new width may give an image other
// cells.
func (m Model) onSize(msg term.WindowSizeMsg) (term.Model, term.Cmd) {
	resized := msg.Width != m.w
	m.w, m.h = msg.Width, msg.Height
	m.resizeComposer()
	if resized && m.st.Graphics.On {
		return m.dispatch(state.ImagesRefit{})
	}

	return m, nil
}

// onGraphics takes the terminal's report that it draws images, and each
// image sent.
func (m Model) onGraphics(msg term.Msg) (term.Model, term.Cmd) {
	switch msg := msg.(type) {
	case term.GraphicsMsg:
		return m.dispatch(state.GraphicsReported{CellWidth: msg.CellWidth, CellHeight: msg.CellHeight, Base: rand.Uint32()}) //nolint:gosec // an ID, not a secret
	case imageSentMsg:
		return m.onImageSent(msg)
	}

	return m, nil
}

// onImageSent records one image sent and sends the next.
func (m Model) onImageSent(msg imageSentMsg) (term.Model, term.Cmd) {
	next, cmd := m.dispatch(msg.result)
	nm, ok := next.(Model)
	if !ok {
		return next, cmd
	}

	return nm, term.Batch(cmd, nm.showNext(msg.rest))
}

// runGraphics runs the images' effects; ok is false for any other.
func (m Model) runGraphics(e state.Effect) (term.Cmd, bool) {
	show, ok := e.(state.EffShowImages)
	if !ok {
		return nil, false
	}

	return m.showNext(show), true
}

// showNext sends the first of the images whose cells the terminal does not
// show yet, as the window is now wide; the rest follow when it is sent.
func (m Model) showNext(e state.EffShowImages) term.Cmd {
	store := m.deps.Images
	for len(e.Images) > 0 {
		img := e.Images[0]
		e.Images = e.Images[1:]
		cols, rows, pw, ph := images.Cells(img.Width, img.Height, e.CellWidth, e.CellHeight, m.w-imageMargin)
		if cols == 0 {
			continue
		}
		if shown, ok := m.st.Graphics.Image(img.Ref); ok && shown.ID == img.ID && shown.Cols == cols && shown.Rows == rows {
			continue
		}
		rest := e

		return func() term.Msg {
			if store == nil {
				return imageSentMsg{result: state.ImageNotShown{Ref: img.Ref, ID: img.ID, Err: errNoStore}, rest: rest}
			}
			seq, err := placeImage(*store, img, cols, rows, pw, ph, e.CellWidth, e.CellHeight)
			if err != nil {
				return imageSentMsg{result: state.ImageNotShown{Ref: img.Ref, ID: img.ID, Err: err}, rest: rest}
			}
			shown := state.ImageShown{Ref: img.Ref, ID: img.ID, Cols: cols, Rows: rows}

			return term.PutImage(img.ID, seq, imageSentMsg{result: shown, rest: rest})
		}
	}

	return nil
}

// placeImage is the sequence that sends an image's preview to the terminal
// and places it virtually in cols×rows cells: kitty's graphics protocol,
// as PNG, in chunks, quietly (q=2), so no answer comes back as input, and
// without moving the cursor (C=1).
func placeImage(store images.Store, img state.ImageToShow, cols, rows, pw, ph, cw, ch int) (string, error) {
	pic, err := store.Preview(img.Ref, pw, ph, cols, rows, cw, ch)
	if err != nil {
		return "", err //nolint:wrapcheck // the store says what failed
	}
	var b strings.Builder
	err = kitty.EncodeGraphics(&b, pic, &kitty.Options{
		Action: kitty.TransmitAndPut, ID: int(img.ID), Format: kitty.PNG, Transmission: kitty.Direct,
		Chunk: true, VirtualPlacement: true, Columns: cols, Rows: rows, Quiet: 2,
		DoNotMoveCursor: true, // as Codex: the screen knows where it left the cursor
	})
	if err != nil {
		return "", err //nolint:wrapcheck // the encoder says what failed
	}

	return b.String(), nil
}
