package state

import (
	"slices"
	"strings"
)

// The composer's thumbnails: in a terminal that draws images, each image
// attached to the draft (State.Attached) shows above it as a small tile,
// as Codex shows the images you paste (codex-rs/tui/src/transcript_image/
// composer.rs). A thumbnail is an image of its own, with its own ID, sent
// like a message's preview (EffShowImage with Thumb set) but ahead of the
// queue, and deleted from the terminal once the draft no longer has its
// image. Its key in Graphics is thumbPrefix and the image's reference.

const thumbPrefix = "thumb:"

func imageKey(ref string, thumb bool) string {
	if thumb {
		return thumbPrefix + ref
	}

	return ref
}

func splitKey(key string) (ref string, thumb bool) {
	if ref, ok := strings.CutPrefix(key, thumbPrefix); ok {
		return ref, true
	}

	return key, false
}

// Thumb is the composer's thumbnail of the image with that reference, and
// whether the terminal shows it.
func (g Graphics) Thumb(ref string) (ShownImage, bool) { return g.Image(thumbPrefix + ref) }

// Thumbs is the graphics with the thumbnails only, for a view whose
// transcript is not the session's (an agent's): its messages show no image
// the session sent.
func (g Graphics) Thumbs() Graphics {
	out := g
	out.images = make(map[string]ShownImage, len(g.thumbs))
	for key, img := range g.images {
		if _, thumb := splitKey(key); thumb {
			out.images[key] = img
		}
	}

	return out
}

// retryThumb asks again for the thumbnail of an image attached afresh if
// it could not be sent: attaching it put its file back in the store under
// the same reference. It is not shown until the answer.
func (s *State) retryThumb(ref string) {
	g := &s.Graphics
	key := thumbPrefix + ref
	if img, ok := g.images[key]; ok && img.Failed {
		g.images[key] = ShownImage{ID: img.ID, Width: img.Width, Height: img.Height}
		g.queued = append([]string{key}, slices.DeleteFunc(g.queued, func(k string) bool { return k == key })...)
	}
}

// noteThumbs gives each image attached to the draft a thumbnail, asked for
// before the images queued, and forgets the thumbnails of images the
// draft no longer has.
func (s *State) noteThumbs() {
	g := &s.Graphics
	if !g.On || len(s.Attached) == 0 && len(g.thumbs) == 0 {
		return
	}
	want := make(map[string]bool, len(s.Attached))
	var added []string
	for _, img := range s.Attached {
		key := thumbPrefix + img.Ref
		want[key] = true
		if g.thumbs[key] {
			continue
		}
		if g.images == nil {
			g.images = map[string]ShownImage{}
		}
		if g.thumbs == nil {
			g.thumbs = map[string]bool{}
		}
		id := (g.base-1+g.next)%maxImageID + 1
		g.next++
		g.images[key] = ShownImage{ID: id, Width: img.Width, Height: img.Height}
		g.thumbs[key] = true
		added = append(added, key)
	}
	if len(added) > 0 {
		g.queued = append(added, g.queued...) // the draft's first: you just pasted them
	}
	var gone []uint32
	for key := range g.thumbs {
		if !want[key] {
			gone = append(gone, g.images[key].ID)
			delete(g.images, key)
			delete(g.thumbs, key)
		}
	}
	if len(gone) > 0 {
		slices.Sort(gone)
		g.dropped = append(g.dropped, gone...)
		g.queued = slices.DeleteFunc(g.queued, func(key string) bool { _, thumb := splitKey(key); return thumb && !want[key] })
	}
}
