package state

import (
	"cmp"
	"slices"
	"strings"

	"github.com/viktordanov/uah/internal/images"
)

// Graphics is what the terminal draws beyond text, and the images of your
// messages it shows. It is off until the shell reports a terminal that
// draws kitty's Unicode placeholders (GraphicsReported); then each image
// in a message gets an ID, the shell sends it to the terminal
// (EffShowImage), and once it is there (ImageShown) the message draws it
// under its text, cols×rows cells. Elsewhere, and until then, the message
// shows only its [Image #N] placeholders, as before.
//
// One image is sent at a time: the next is asked for when the one before
// it is shown or not, so a send for an older width never lands after one
// for the new width. Every effect that asks for an image must be run,
// or the images after it wait.
type Graphics struct {
	// On says the terminal draws images.
	On bool
	// CellWidth and CellHeight are a cell's size in pixels, 0 when unknown.
	CellWidth, CellHeight int
	// Gen changes when images are forgotten: a message drawn before may
	// name an ID that is gone, or given to another image.
	Gen uint64
	// images are the images given an ID, by their reference in the store.
	images map[string]ShownImage
	// base is the first ID; next counts the IDs given.
	base, next uint32
	// queued are the images to send, in order, each once.
	queued []string
	// sending says an image was asked for and its answer has not come.
	sending bool
	// dropped are the IDs of images no message has now, for the terminal
	// to delete (EffDropImages).
	dropped []uint32
	// thumbs are the keys of the composer's thumbnails (thumbs.go).
	thumbs map[string]bool
}

// ShownImage is an image the terminal shows, or is about to.
type ShownImage struct {
	// ID is the image's ID in the terminal, drawn as the placeholder
	// cells' foreground colour.
	ID uint32
	// Cols and Rows are the cells it is placed in, 0 until it is shown.
	Cols, Rows int
	// CellWidth and CellHeight are the cell's pixels it was sent for: its
	// preview fills cols×rows such cells.
	CellWidth, CellHeight int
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

// ImageShown says the terminal has the image, placed in cols×rows cells of
// CellWidth×CellHeight pixels.
type ImageShown struct {
	Ref                   string
	Thumb                 bool // the composer's thumbnail of the image
	ID                    uint32
	Cols, Rows            int
	CellWidth, CellHeight int
}

// ImageNotShown says an image could not be sent: the store has no such file,
// or it does not decode.
type ImageNotShown struct {
	Ref   string
	Thumb bool
	ID    uint32
	Err   error
}

// EffShowImage asks the shell to send an image to the terminal, placed in
// the cells its pixels take at the cell size given, and to answer with
// ImageShown or ImageNotShown.
type EffShowImage struct {
	Image                 ImageToShow
	CellWidth, CellHeight int
}

func (EffShowImage) effect() {}

// EffDropImages asks the shell to delete images from the terminal: the
// transcript no longer has them.
type EffDropImages struct{ IDs []uint32 }

func (EffDropImages) effect() {}

// ImageToShow is one image to send: its reference in the store, its ID,
// and its pixels. Thumb asks for the composer's thumbnail of the image, a
// tile of images.ThumbCols×images.ThumbRows cells, in place of its
// preview in the transcript.
type ImageToShow struct {
	Ref           string
	Thumb         bool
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
				s.noteImages(&s.Items[i], false)
			}
		} else if changed {
			g.CellWidth, g.CellHeight = e.CellWidth, e.CellHeight
			g.requeue()
		}
	case ImagesRefit:
		if g.On {
			g.requeue()
		}
	case ImageShown, ImageNotShown:
		s.onImageAnswer(e)
	default:
		return false
	}

	return true
}

// onImageAnswer takes the shell's answer for the image asked for.
func (s *State) onImageAnswer(ev any) {
	g := &s.Graphics
	switch e := ev.(type) {
	case ImageShown:
		g.sending = false
		key := imageKey(e.Ref, e.Thumb)
		img, ok := g.images[key]
		switch {
		case !ok || img.ID != e.ID:
			g.dropped = append(g.dropped, e.ID) // its messages left while it was sent
		default:
			redraw := img.Cols != e.Cols || img.Rows != e.Rows || img.Failed
			img.Cols, img.Rows, img.CellWidth, img.CellHeight, img.Failed = e.Cols, e.Rows, e.CellWidth, e.CellHeight, false
			g.images[key] = img
			if redraw && !e.Thumb {
				s.redrawImage(e.Ref)
			}
		}
	case ImageNotShown:
		g.sending = false
		key := imageKey(e.Ref, e.Thumb)
		if img, ok := g.images[key]; ok && img.ID == e.ID {
			img.Failed = true
			g.images[key] = img
			if !e.Thumb {
				s.redrawImage(e.Ref)
			}
			why := "unknown error"
			if e.Err != nil {
				why = e.Err.Error()
			}
			s.notice(LevelDebug, "image "+e.Ref+" not shown: "+why)
		}
	}
}

// requeue asks for every image that was given an ID again, in the order
// of their IDs.
func (g *Graphics) requeue() {
	refs := make([]string, 0, len(g.images))
	for ref, img := range g.images {
		if !img.Failed {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, func(a, b string) int { return cmp.Compare(g.images[a].ID-g.base, g.images[b].ID-g.base) })
	for _, ref := range refs {
		g.enqueue(ref)
	}
}

// enqueue queues an image to be sent, unless it is queued already.
func (g *Graphics) enqueue(ref string) {
	if !slices.Contains(g.queued, ref) {
		g.queued = append(g.queued, ref)
	}
}

// forgetImages forgets the images no message of yours has now, as after
// the transcript was cleared, switched, or cut by going back, and has the
// terminal delete them.
func (s *State) forgetImages() {
	g := &s.Graphics
	if len(g.images) == 0 {
		return
	}
	kept := map[string]bool{}
	for i := range s.Items {
		if it := &s.Items[i]; it.Kind == KindUser && strings.Contains(it.Raw, "<uah-image ") {
			_, imgs := images.Split(it.Raw)
			for _, img := range imgs {
				kept[img.Ref] = true
			}
		}
	}
	for key, img := range g.images {
		if !kept[key] && !g.thumbs[key] {
			delete(g.images, key)
			g.dropped = append(g.dropped, img.ID)
		}
	}
	if len(g.dropped) > 0 {
		g.Gen++
	}
	g.queued = slices.DeleteFunc(g.queued, func(key string) bool { return !kept[key] && !g.thumbs[key] })
	slices.Sort(g.dropped)
}

// noteImages gives each image of a message of yours an ID and queues it to
// be sent, once the terminal draws images. retry asks again for an image
// that could not be sent, as for a new message that attaches it: pasting
// it again puts its file back in the store under the same reference.
func (s *State) noteImages(it *Item, retry bool) {
	g := &s.Graphics
	if !g.On || it.Kind != KindUser || !strings.Contains(it.Raw, "<uah-image ") {
		return
	}
	_, imgs := images.Split(it.Raw)
	for _, img := range imgs {
		if known, ok := g.images[img.Ref]; ok {
			if retry && known.Failed {
				// Not shown until the answer: the cells it was placed in
				// before it failed may not be the terminal's now.
				known.Failed, known.Cols, known.Rows, known.CellWidth, known.CellHeight = false, 0, 0, 0, 0
				g.images[img.Ref] = known
				g.enqueue(img.Ref)
			}

			continue
		}
		if g.images == nil {
			g.images = map[string]ShownImage{}
		}
		id := (g.base-1+g.next)%maxImageID + 1
		g.next++
		g.images[img.Ref] = ShownImage{ID: id, Width: img.Width, Height: img.Height}
		g.enqueue(img.Ref)
	}
}

// showImages asks the terminal to delete the images dropped, and for the
// first queued image when none is being sent.
func (s *State) showImages() []Effect {
	g := &s.Graphics
	var out []Effect
	if len(g.dropped) > 0 {
		out = append(out, EffDropImages{IDs: g.dropped})
		g.dropped = nil
	}
	for !g.sending && len(g.queued) > 0 {
		key := g.queued[0]
		g.queued = g.queued[1:]
		if img, ok := g.images[key]; ok {
			g.sending = true
			ref, thumb := splitKey(key)
			out = append(out, EffShowImage{
				Image:     ImageToShow{Ref: ref, Thumb: thumb, ID: img.ID, Width: img.Width, Height: img.Height},
				CellWidth: g.CellWidth, CellHeight: g.CellHeight,
			})
		}
	}

	return out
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
