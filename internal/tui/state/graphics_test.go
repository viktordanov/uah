package state_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/images"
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
		if show, ok := e.(state.EffShowImages); ok {
			out = append(out, show.Images...)
		}
	}

	return out
}

// Until the terminal says it draws images, no image is asked for; then
// every image in the transcript is, once, each with its own ID from the
// base, also an image named by two messages.
func TestImagesAskedOnceTheTerminalDrawsThem(t *testing.T) {
	s, effects := apply(opened(), messageWith("u1", ref('a'), ref('b')), messageWith("u2", ref('a')))
	assert.Empty(t, shows(effects), "a terminal without images")
	assert.False(t, s.Graphics.On)

	s, effects = apply(s, state.GraphicsReported{CellWidth: 9, CellHeight: 18, Base: 500})
	require.Equal(t, []state.ImageToShow{
		{Ref: ref('a'), ID: 500, Width: 100, Height: 50},
		{Ref: ref('b'), ID: 501, Width: 200, Height: 50},
	}, shows(effects))
	assert.Equal(t, state.EffShowImages{Images: shows(effects), CellWidth: 9, CellHeight: 18}, effects[0])

	_, effects = apply(s, messageWith("u3", ref('b'), ref('c')))
	assert.Equal(t, []state.ImageToShow{{Ref: ref('c'), ID: 502, Width: 200, Height: 50}}, shows(effects), "only the new image")
}

// An image shows once the terminal has it, and the messages that name it
// are drawn again; a report for another ID (an older send) changes
// nothing.
func TestImageShownRedrawsItsMessages(t *testing.T) {
	s, _ := apply(opened(), state.GraphicsReported{Base: 7}, messageWith("u1", ref('a')), messageWith("u2", ref('b')))
	_, ok := s.Graphics.Image(ref('a'))
	assert.False(t, ok, "not before it is shown")
	v1, v2 := s.Items[s.Order("msg:u1")].Version, s.Items[s.Order("msg:u2")].Version

	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 99, Cols: 4, Rows: 2})
	_, ok = s.Graphics.Image(ref('a'))
	assert.False(t, ok, "another ID")

	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 7, Cols: 4, Rows: 2})
	img, ok := s.Graphics.Image(ref('a'))
	require.True(t, ok)
	assert.Equal(t, state.ShownImage{ID: 7, Cols: 4, Rows: 2, Width: 100, Height: 50}, img)
	assert.Greater(t, s.Items[s.Order("msg:u1")].Version, v1)
	assert.Equal(t, v2, s.Items[s.Order("msg:u2")].Version)

	s, _ = apply(s, state.ImageNotShown{Ref: ref('a'), ID: 7, Err: assert.AnError})
	_, ok = s.Graphics.Image(ref('a'))
	assert.False(t, ok)
}

// A new cell size or window width asks for every image again, for the
// shell to place those whose cells change; one that failed stays out.
func TestImagesAskedAgainOnARefit(t *testing.T) {
	s, _ := apply(opened(), state.GraphicsReported{CellWidth: 8, CellHeight: 16, Base: 1}, messageWith("u1", ref('a'), ref('b')))
	s, _ = apply(s, state.ImageNotShown{Ref: ref('b'), ID: 2})

	_, effects := apply(s, state.ImagesRefit{})
	assert.Equal(t, []state.ImageToShow{{Ref: ref('a'), ID: 1, Width: 100, Height: 50}}, shows(effects))

	_, effects = apply(s, state.GraphicsReported{CellWidth: 8, CellHeight: 16, Base: 1})
	assert.Empty(t, shows(effects), "the same cell")

	_, effects = apply(s, state.GraphicsReported{CellWidth: 16, CellHeight: 32, Base: 1})
	require.Len(t, effects, 1)
	assert.Equal(t, state.EffShowImages{Images: []state.ImageToShow{{Ref: ref('a'), ID: 1, Width: 100, Height: 50}}, CellWidth: 16, CellHeight: 32}, effects[0])
}

// IDs stay within the 24 bits of a colour and are never 0.
func TestImageIDsFitAColour(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{Base: 1<<24 - 1}, messageWith("u1", ref('a'), ref('b')))
	assert.Equal(t, []uint32{1<<24 - 1, 1}, []uint32{shows(effects)[0].ID, shows(effects)[1].ID})

	_, effects = apply(s, state.GraphicsReported{Base: 1 << 24})
	assert.Empty(t, effects, "reported again with the same cell")
	_, effects = apply(opened(), state.GraphicsReported{Base: 1 << 24}, messageWith("u1", ref('a')))
	assert.Equal(t, uint32(1), shows(effects)[0].ID, "a base past 24 bits wraps, never to 0")
}
