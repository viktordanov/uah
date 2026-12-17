package state_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
)

func ref(c byte) string { return strings.Repeat(string(c), 64) + ".png" }

// messageWith is your message with one image per reference.
func messageWith(id string, refs ...string) core.UserMessage {
	var imgs []images.Image
	for i, r := range refs {
		imgs = append(imgs, images.Image{Label: images.Label(i + 1), Ref: r, Width: 100 * (i + 1), Height: 50})
	}

	return core.UserMessage{ID: id, Text: images.Join("look", imgs)}
}

func shows(effects []state.Effect) []state.ImageToShow {
	var out []state.ImageToShow
	for _, e := range effects {
		if show, ok := e.(state.EffShowImage); ok {
			out = append(out, show.Image)
		}
	}

	return out
}

func drops(effects []state.Effect) []uint32 {
	var out []uint32
	for _, e := range effects {
		if drop, ok := e.(state.EffDropImages); ok {
			out = append(out, drop.IDs...)
		}
	}

	return out
}

// answer plays the shell: it shows each image asked for, in 2×1 cells,
// until none is asked for, and returns every image asked for in order.
func answer(s state.State, effects []state.Effect) (state.State, []state.ImageToShow) {
	var all []state.ImageToShow
	for asked := shows(effects); len(asked) > 0; asked = shows(effects) {
		all = append(all, asked...)
		img := asked[0]
		s, effects = apply(s, state.ImageShown{Ref: img.Ref, ID: img.ID, Cols: 2, Rows: 1})
	}

	return s, all
}

// Until the terminal says it draws images, no image is asked for; then
// every image in the transcript is, once, each with its own ID from the
// base, also an image named by two messages. One is asked for at a time:
// the next when the shell answers for the one before.
func TestImagesAskedOnceTheTerminalDrawsThem(t *testing.T) {
	s, effects := apply(opened(), messageWith("u1", ref('a'), ref('b')), messageWith("u2", ref('a')))
	assert.Empty(t, shows(effects), "a terminal without images")
	assert.False(t, s.Graphics.On)

	s, effects = apply(s, state.GraphicsReported{CellWidth: 9, CellHeight: 18, Base: 500})
	require.Equal(t, []state.Effect{state.EffShowImage{
		Image: state.ImageToShow{Ref: ref('a'), ID: 500, Width: 100, Height: 50}, CellWidth: 9, CellHeight: 18,
	}}, effects, "the first image only")
	s, effects = apply(s, messageWith("u3", ref('c')))
	assert.Empty(t, shows(effects), "none while one is being sent")

	s, effects = apply(s, state.ImageShown{Ref: ref('a'), ID: 500, Cols: 2, Rows: 1})
	assert.Equal(t, []state.ImageToShow{{Ref: ref('b'), ID: 501, Width: 200, Height: 50}}, shows(effects), "then the next")
	s, asked := answer(s, effects)
	assert.Equal(t, []string{ref('b'), ref('c')}, refsOf(asked))

	_, asked = answer(apply(s, messageWith("u4", ref('b'), ref('d'))))
	assert.Equal(t, []state.ImageToShow{{Ref: ref('d'), ID: 503, Width: 200, Height: 50}}, asked, "only the new image")
}

// An image shows once the terminal has it, and the messages that name it
// are drawn again; an answer for another ID (an image that left while it
// was sent) has the terminal delete that one.
func TestImageShownRedrawsItsMessages(t *testing.T) {
	s, _ := apply(opened(), state.GraphicsReported{Base: 7}, messageWith("u1", ref('a')), messageWith("u2", ref('b')))
	_, ok := s.Graphics.Image(ref('a'))
	assert.False(t, ok, "not before it is shown")
	v1, v2 := s.Items[s.Order("msg:u1")].Version, s.Items[s.Order("msg:u2")].Version

	s, effects := apply(s, state.ImageShown{Ref: ref('a'), ID: 99, Cols: 4, Rows: 2})
	_, ok = s.Graphics.Image(ref('a'))
	assert.False(t, ok, "another ID")
	assert.Equal(t, []uint32{99}, drops(effects))

	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 7, Cols: 4, Rows: 2})
	img, ok := s.Graphics.Image(ref('a'))
	require.True(t, ok)
	assert.Equal(t, state.ShownImage{ID: 7, Cols: 4, Rows: 2, Width: 100, Height: 50}, img)
	v := s.Items[s.Order("msg:u1")].Version
	assert.Greater(t, v, v1)
	assert.Equal(t, v2, s.Items[s.Order("msg:u2")].Version)

	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 7, Cols: 4, Rows: 2})
	assert.Equal(t, v, s.Items[s.Order("msg:u1")].Version, "the same cells draw nothing again")

	s, _ = apply(s, state.ImageNotShown{Ref: ref('a'), ID: 7, Err: assert.AnError})
	_, ok = s.Graphics.Image(ref('a'))
	assert.False(t, ok)
}

// A new cell size or window width asks for every image again, in order,
// for the shell to place those whose cells change; one that failed stays
// out. A refit while an image is being sent asks for that image again
// after its answer, so the last send is for the newest width.
func TestImagesAskedAgainOnARefit(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{CellWidth: 8, CellHeight: 16, Base: 1}, messageWith("u1", ref('a'), ref('b'), ref('c')))
	s, _ = answer(s, effects)
	s, _ = apply(s, state.ImageNotShown{Ref: ref('b'), ID: 2})

	s, asked := answer(apply(s, state.ImagesRefit{}))
	assert.Equal(t, []string{ref('a'), ref('c')}, refsOf(asked))

	s, effects = apply(s, state.GraphicsReported{CellWidth: 8, CellHeight: 16, Base: 1})
	assert.Empty(t, shows(effects), "the same cell")

	s, effects = apply(s, state.GraphicsReported{CellWidth: 16, CellHeight: 32, Base: 1})
	assert.Equal(t, []state.Effect{state.EffShowImage{Image: state.ImageToShow{Ref: ref('a'), ID: 1, Width: 100, Height: 50}, CellWidth: 16, CellHeight: 32}}, effects)
	s, effects = apply(s, state.ImagesRefit{}) // the window changed while a is sent
	assert.Empty(t, shows(effects))
	s, effects = apply(s, state.ImageShown{Ref: ref('a'), ID: 1, Cols: 5, Rows: 1}) // for the older width
	_, asked = answer(s, effects)
	assert.Equal(t, []string{ref('c'), ref('a')}, refsOf(asked), "a again, after the rest")
}

func refsOf(imgs []state.ImageToShow) []string {
	var out []string
	for _, img := range imgs {
		out = append(out, img.Ref)
	}

	return out
}

// Images no message has now leave: a switch to another session, or going
// back before their message, has the terminal delete them, also one being
// sent when its answer comes; one still named stays.
func TestImagesLeaveWithTheirMessages(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{Base: 10}, messageWith("m1", ref('a')), messageWith("m2", ref('b')), messageWith("m3", ref('a')))
	s, _ = answer(s, effects)

	s, effects = apply(s, engine.Rewound{At: t0, MessageID: "m2"})
	assert.Equal(t, []uint32{11}, drops(effects), "b's message left")
	_, ok := s.Graphics.Image(ref('a'))
	assert.True(t, ok, "a's first message stays")

	s, effects = apply(s, messageWith("m4", ref('c')))
	require.Len(t, shows(effects), 1, "c is being sent")
	s, effects = apply(s, session.SessionOpened{At: t0, ID: "sess-2", Engine: "embedded", Settings: settings()})
	assert.Equal(t, []uint32{10, 12}, drops(effects), "another session")
	_, effects = apply(s, state.ImageShown{Ref: ref('c'), ID: 12, Cols: 2, Rows: 1})
	assert.Equal(t, []uint32{12}, drops(effects), "c, sent after it left")
}

// An image that could not be sent is asked for again when a new message
// attaches it (pasted again, its file is back in the store), not when a
// message that has it changes.
func TestFailedImageAskedAgainWhenAttachedAgain(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{Base: 10}, messageWith("m1", ref('a')))
	require.Len(t, shows(effects), 1)
	s, _ = apply(s, state.ImageNotShown{Ref: ref('a'), ID: 10, Err: assert.AnError})
	s, effects = apply(s, messageWith("m1", ref('a')))
	assert.Empty(t, shows(effects), "the same message again")
	_, effects = apply(s, messageWith("m2", ref('a')))
	assert.Equal(t, []state.ImageToShow{{Ref: ref('a'), ID: 10, Width: 100, Height: 50}}, shows(effects))
}

// A retry after a refit that failed forgets the cells the image had:
// it is not shown until the answer, so the shell sends it again even at
// its old size, and the answer at that size redraws its messages.
func TestRetryAfterAFailedRefitIsNotShown(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: 10}, messageWith("m1", ref('a')))
	require.Len(t, shows(effects), 1)
	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 10, Cols: 4, Rows: 2, CellWidth: 10, CellHeight: 20})
	s, effects = apply(s, state.ImagesRefit{})
	require.Len(t, shows(effects), 1)
	s, _ = apply(s, state.ImageNotShown{Ref: ref('a'), ID: 10, Err: assert.AnError})

	s, effects = apply(s, messageWith("m2", ref('a')))
	require.Len(t, shows(effects), 1, "asked again")
	img, ok := s.Graphics.Image(ref('a'))
	assert.False(t, ok, "not shown before the answer")
	assert.Equal(t, [4]int{0, 0, 0, 0}, [4]int{img.Cols, img.Rows, img.CellWidth, img.CellHeight}, "the old cells are gone")

	v := s.Items[s.Order("msg:m1")].Version
	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 10, Cols: 4, Rows: 2, CellWidth: 10, CellHeight: 20})
	_, ok = s.Graphics.Image(ref('a'))
	assert.True(t, ok, "shown at its old size")
	assert.Greater(t, s.Items[s.Order("msg:m1")].Version, v, "the first message draws it again")
}

// /clear empties the transcript, and its images leave too.
func TestImagesLeaveOnClear(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{Base: 10}, messageWith("m1", ref('a')))
	s, _ = answer(s, effects)
	_, effects = apply(s, state.Submit{Text: "/clear"})
	assert.Equal(t, []uint32{10}, drops(effects))
}

// IDs stay within the 24 bits of a colour and are never 0.
func TestImageIDsFitAColour(t *testing.T) {
	s, asked := answer(apply(opened(), state.GraphicsReported{Base: 1<<24 - 1}, messageWith("u1", ref('a'), ref('b'))))
	assert.Equal(t, []uint32{1<<24 - 1, 1}, []uint32{asked[0].ID, asked[1].ID})

	_, effects := apply(s, state.GraphicsReported{Base: 1 << 24})
	assert.Empty(t, effects, "reported again with the same cell")
	_, effects = apply(opened(), state.GraphicsReported{Base: 1 << 24}, messageWith("u1", ref('a')))
	assert.Equal(t, uint32(1), shows(effects)[0].ID, "a base past 24 bits wraps, never to 0")
}
