package bubble

import (
	"errors"
	"image"
	"math/rand/v2"
	"strings"

	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// Images in the transcript: term reports a terminal that draws kitty's
// Unicode placeholders (term.GraphicsMsg), the reducer gives each image of
// your messages an ID and asks for it (state.EffShowImage), and the shell
// reads it from the store, scales it to its preview, and sends it to the
// terminal as a virtual placement (term.PutImage), off the update loop.
// The answer (ImageShown or ImageNotShown) lets the reducer ask for the
// next, one image at a time. The renderer then draws its placeholder
// cells. Images the transcript dropped are deleted (term.DropImages).

// imageMargin is the cells of a row an image leaves free: the band's
// indent before it and as many after it.
const imageMargin = 4

// errNoStore is an image to show without an image store.
var errNoStore = errors.New("no image store")

// imageSentMsg is the answer for an image asked for: state.ImageShown or
// state.ImageNotShown.
type imageSentMsg struct{ result any }

// onSize takes the window's new size; a new width may give an image other
// cells.
func (m Model) onSize(msg term.WindowSizeMsg) (term.Model, term.Cmd) {
	resized := msg.Width != m.w
	// Resize notifications can coalesce. Even the same dimensions
	// require a fresh selection and a draw independent of old callbacks.
	m.drawnApproval = &shownApproval{}
	m.approvalPage = 0
	if a, ok := m.st.PendingApproval(); ok && a.Selected != "" {
		m.st, _ = state.Reduce(m.st, state.SelectAccess{})
	}
	m.w, m.h = msg.Width, msg.Height
	var effects []state.Effect
	m.st, effects = state.Reduce(m.st, state.HistoryResize(m.h))
	cmds := m.apply(effects)
	if p := m.st.Peek; p != nil && !p.Loading && p.Link.Screenshot() {
		m.st.Peek = &state.Peek{Link: p.Link, Loading: true}
		refit, _ := m.runLinks(state.EffPeekFile{Link: p.Link})
		cmds = append(cmds, refit)
	}
	m.resizeComposer()
	if resized && m.st.Graphics.On {
		next, refit := m.dispatch(state.ImagesRefit{})

		return next, term.Batch(append(cmds, refit)...)
	}

	return m, term.Batch(cmds...)
}

// onGraphics takes the terminal's report that it draws images, and the
// answer for each image asked for.
func (m Model) onGraphics(msg term.Msg) (term.Model, term.Cmd) {
	switch msg := msg.(type) {
	case term.GraphicsMsg:
		return m.dispatch(state.GraphicsReported{CellWidth: msg.CellWidth, CellHeight: msg.CellHeight, Base: rand.Uint32()}) //nolint:gosec // an ID, not a secret
	case imageSentMsg:
		return m.dispatch(msg.result)
	}

	return m, nil
}

// runGraphics runs the images' effects; ok is false for any other.
func (m Model) runGraphics(e state.Effect) (term.Cmd, bool) {
	switch e := e.(type) {
	case state.EffShowImage:
		return m.showImage(e), true
	case state.EffDropImages:
		ids := e.IDs

		return func() term.Msg { return term.DropImages(ids...) }, true
	}

	return nil, false
}

// showImage sends an image in the cells it takes as the window is now
// wide, unless the terminal shows it in those cells already.
func (m Model) showImage(e state.EffShowImage) term.Cmd {
	img, store := e.Image, m.deps.Images
	cols, rows, pw, ph := images.Cells(img.Width, img.Height, e.CellWidth, e.CellHeight, m.w-imageMargin)
	shown, ok := m.st.Graphics.Image(img.Ref)
	if img.Thumb {
		cols, rows = images.ThumbCols, images.ThumbRows
		shown, ok = m.st.Graphics.Thumb(img.Ref)
	}
	same := ok && shown.ID == img.ID && shown.Cols == cols && shown.Rows == rows &&
		shown.CellWidth == e.CellWidth && shown.CellHeight == e.CellHeight // the preview is padded to whole cells
	if cols == 0 || same {
		answer := state.ImageShown{Ref: img.Ref, Thumb: img.Thumb, ID: img.ID}
		if ok {
			answer.Cols, answer.Rows, answer.CellWidth, answer.CellHeight = shown.Cols, shown.Rows, shown.CellWidth, shown.CellHeight
		}

		return func() term.Msg { return imageSentMsg{result: answer} }
	}

	return func() term.Msg {
		notShown := func(err error) term.Msg {
			return imageSentMsg{result: state.ImageNotShown{Ref: img.Ref, Thumb: img.Thumb, ID: img.ID, Err: err}}
		}
		if store == nil {
			return notShown(errNoStore)
		}
		var pic image.Image
		var err error
		if img.Thumb {
			pic, err = store.Thumbnail(img.Ref, e.CellWidth, e.CellHeight)
		} else {
			pic, err = store.Preview(img.Ref, pw, ph, cols, rows, e.CellWidth, e.CellHeight)
		}
		if err != nil {
			return notShown(err)
		}
		seq, err := placeImage(pic, img.ID, cols, rows)
		if err != nil {
			return notShown(err)
		}
		shown := state.ImageShown{Ref: img.Ref, Thumb: img.Thumb, ID: img.ID, Cols: cols, Rows: rows, CellWidth: e.CellWidth, CellHeight: e.CellHeight}

		return term.PutImageOr(img.ID, seq, imageSentMsg{result: shown}, notShown)
	}
}

// placeImage is the sequence that sends an image (a preview or a tile) to the terminal
// and places it virtually in cols×rows cells: kitty's graphics protocol,
// as PNG, in chunks, quietly (q=2), so no answer comes back as input, and
// without moving the cursor (C=1).
func placeImage(pic image.Image, id uint32, cols, rows int) (string, error) {
	var b strings.Builder
	err := kitty.EncodeGraphics(&b, pic, &kitty.Options{
		Action: kitty.TransmitAndPut, ID: int(id), Format: kitty.PNG, Transmission: kitty.Direct,
		Chunk: true, VirtualPlacement: true, Columns: cols, Rows: rows, Quiet: 2,
		DoNotMoveCursor: true, // as Codex: the screen knows where it left the cursor
	})
	if err != nil {
		return "", err //nolint:wrapcheck // the encoder says what failed
	}

	return b.String(), nil
}
