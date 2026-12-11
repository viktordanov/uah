package state

import (
	"strings"

	"github.com/viktordanov/uah/internal/images"
)

// Graphics is what the terminal draws beyond text, and the images of your
// messages it shows. It is off until the shell reports a terminal that
// draws kitty's Unicode placeholders (GraphicsReported); then each image
// in a message gets an ID, the shell sends it to the terminal
// (EffShowImages), and once it is there (ImageShown) the message draws it
// under its text, cols×rows cells. Elsewhere, and until then, the message
// shows only its [Image #N] placeholders, as before.
type Graphics struct {
	// On says the terminal draws images.
	On bool
	// CellWidth and CellHeight are a cell's size in pixels, 0 when unknown.
	CellWidth, CellHeight int
	// images are the images given an ID, by their reference in the store.
	images map[string]ShownImage
	// base is the first ID; next counts the IDs given.
	base, next uint32
	// queued are the images to send after the event (showImages).
	queued []string
}

// ShownImage is an image the terminal shows, or is about to.
type ShownImage struct {
	// ID is the image's ID in the terminal, drawn as the placeholder
	// cells' foreground colour.
	ID uint32
	// Cols and Rows are the cells it is placed in, 0 until it is shown.
	Cols, Rows int
	// Width and Height are its pixels, from the message's tag.
	Width, Height int
	// Failed says it could not be sent; the message shows no image.
	Failed bool
}

// Image is the image with that reference in the store, and whether the
// terminal shows it.
func (g Graphics) Image(ref string) (ShownImage, bool) {
	img, ok := g.images[ref]

	return img, ok && g.On && img.Cols > 0 && img.Rows > 0 && !img.Failed
}

// maxImageID keeps an ID within the 24 bits of a true colour.
const maxImageID = 1<<24 - 1

// GraphicsReported is the shell's word that the terminal draws images,
// with a cell's size in pixels (0 when unknown). Base is the first image
// ID, which the shell picks at random, so the IDs do not meet those of
// another program in the same terminal.
type GraphicsReported struct {
	CellWidth, CellHeight int
	Base                  uint32
}

// ImagesRefit asks for every shown image again, as after the window's
// width changed: the shell sends again those whose cells change.
type ImagesRefit struct{}

// ImageShown says the terminal has the image, placed in cols×rows cells.
type ImageShown struct {
	Ref        string
	ID         uint32
	Cols, Rows int
}

// ImageNotShown says an image could not be sent: the store has no such file,
// or it does not decode.
type ImageNotShown struct {
	Ref string
	ID  uint32
	Err error
}

// EffShowImages asks the shell to send images to the terminal, each placed
// in the cells its pixels take at the cell size given.
type EffShowImages struct {
	Images                []ImageToShow
	CellWidth, CellHeight int
}

func (EffShowImages) effect() {}

// ImageToShow is one image to send: its reference in the store, its ID,
// and its pixels.
type ImageToShow struct {
	Ref           string
	ID            uint32
	Width, Height int
}

// onGraphics handles the graphics intents and reports whether ev was one;
// the images they ask for go out after the event (showImages).
func (s *State) onGraphics(ev any) bool {
	g := &s.Graphics
	switch e := ev.(type) {
	case GraphicsReported:
		changed := e.CellWidth != g.CellWidth || e.CellHeight != g.CellHeight
		if !g.On {
			g.On, g.base = true, e.Base%maxImageID
			if g.base == 0 {
				g.base = maxImageID
			}
			g.CellWidth, g.CellHeight = e.CellWidth, e.CellHeight
			for i := range s.Items {
				s.noteImages(&s.Items[i])
			}
		} else if changed {
			g.CellWidth, g.CellHeight = e.CellWidth, e.CellHeight
			g.requeue()
		}
	case ImagesRefit:
		if g.On {
			g.requeue()
		}
	case ImageShown:
		if img, ok := g.images[e.Ref]; ok && img.ID == e.ID {
			img.Cols, img.Rows, img.Failed = e.Cols, e.Rows, false
			g.images[e.Ref] = img
			s.redrawImage(e.Ref)
		}
	case ImageNotShown:
		if img, ok := g.images[e.Ref]; ok && img.ID == e.ID {
			img.Failed = true
			g.images[e.Ref] = img
			s.redrawImage(e.Ref)
			why := "unknown error"
			if e.Err != nil {
				why = e.Err.Error()
			}
			s.notice(LevelDebug, "image "+e.Ref+" not shown in the transcript: "+why)
		}
	default:
		return false
	}

	return true
}

// requeue asks for every image that was given an ID again.
func (g *Graphics) requeue() {
	for ref, img := range g.images {
		if !img.Failed {
			g.queued = append(g.queued, ref)
		}
	}
}

// noteImages gives each image of a message of yours an ID and queues it to
// be sent, once the terminal draws images.
func (s *State) noteImages(it *Item) {
	g := &s.Graphics
	if !g.On || it.Kind != KindUser || !strings.Contains(it.Raw, "<uah-image ") {
		return
	}
	_, imgs := images.Split(it.Raw)
	for _, img := range imgs {
		if _, ok := g.images[img.Ref]; ok {
			continue
		}
		if g.images == nil {
			g.images = map[string]ShownImage{}
		}
		id := (g.base-1+g.next)%maxImageID + 1
		g.next++
		g.images[img.Ref] = ShownImage{ID: id, Width: img.Width, Height: img.Height}
		g.queued = append(g.queued, img.Ref)
	}
}

// showImages asks for the queued images, in the order they were queued.
func (s *State) showImages() []Effect {
	g := &s.Graphics
	refs := g.queued
	g.queued = nil
	var out []ImageToShow
	seen := map[string]bool{}
	for _, ref := range refs {
		img, ok := g.images[ref]
		if !ok || seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ImageToShow{Ref: ref, ID: img.ID, Width: img.Width, Height: img.Height})
	}
	if len(out) == 0 {
		return nil
	}

	return []Effect{EffShowImages{Images: out, CellWidth: g.CellWidth, CellHeight: g.CellHeight}}
}

// redrawImage raises the version of each message of yours with the image,
// so it is drawn again with it.
func (s *State) redrawImage(ref string) {
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == KindUser && strings.Contains(it.Raw, ref) {
			it.Version++
		}
	}
}
