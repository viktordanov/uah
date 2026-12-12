package state_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/tui/state"
)

// An image attached to the draft gets a thumbnail, asked for before the
// transcript's images; it is shown once the shell answers, and leaves the
// terminal when the draft no longer has the image, as after a send.
func TestThumbnailOfAnAttachedImage(t *testing.T) {
	s, effects := apply(opened(), state.ImageAttached{Image: stored("a")})
	assert.Empty(t, shows(effects), "a terminal without images")

	s, effects = apply(s, state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: 40})
	require.Equal(t, []state.Effect{state.EffShowImage{
		Image: state.ImageToShow{Ref: stored("a").Ref, Thumb: true, ID: 40, Width: 4, Height: 3}, CellWidth: 10, CellHeight: 20,
	}}, effects)
	_, ok := s.Graphics.Thumb(stored("a").Ref)
	assert.False(t, ok, "not before it is shown")

	s, effects = apply(s, state.ImageAttached{Image: stored("b")})
	assert.Empty(t, shows(effects), "one at a time")
	s, effects = apply(s, state.ImageShown{Ref: stored("a").Ref, Thumb: true, ID: 40, Cols: 6, Rows: 3, CellWidth: 10, CellHeight: 20})
	assert.Equal(t, []state.ImageToShow{{Ref: stored("b").Ref, Thumb: true, ID: 41, Width: 4, Height: 3}}, shows(effects))
	thumb, ok := s.Graphics.Thumb(stored("a").Ref)
	require.True(t, ok)
	assert.Equal(t, uint32(40), thumb.ID)
	_, ok = s.Graphics.Image(stored("a").Ref)
	assert.False(t, ok, "the transcript's image is another")

	s, _ = apply(s, state.ImageShown{Ref: stored("b").Ref, Thumb: true, ID: 41, Cols: 6, Rows: 3})
	s, effects = apply(s, state.Submit{Text: "[Image #1] [Image #2] look"})
	assert.Equal(t, []uint32{40, 41}, drops(effects), "sent: the draft has no image")
	_, ok = s.Graphics.Thumb(stored("a").Ref)
	assert.False(t, ok)
}

// A thumbnail that could not be sent is asked for again when the image is
// attached afresh, not on other events.
func TestThumbnailAskedAgainWhenPastedAgain(t *testing.T) {
	s, effects := apply(opened(), state.GraphicsReported{Base: 40}, state.ImageAttached{Image: stored("a")})
	require.Len(t, shows(effects), 1)
	s, _ = apply(s, state.ImageNotShown{Ref: stored("a").Ref, Thumb: true, ID: 40, Err: assert.AnError})
	s, effects = apply(s, state.ImagesRefit{})
	assert.Empty(t, shows(effects), "a refit leaves a failed one out")

	s, effects = apply(s, state.ImageAttached{Image: stored("a")})
	assert.Equal(t, []state.ImageToShow{{Ref: stored("a").Ref, Thumb: true, ID: 40, Width: 4, Height: 3}}, shows(effects))
	_, ok := s.Graphics.Thumb(stored("a").Ref)
	assert.False(t, ok, "not before the answer")
}

// An agent's view shares the draft's thumbnails, not the images the
// session's own messages show.
func TestThumbsLeaveTheTranscriptImages(t *testing.T) {
	s, _ := apply(opened(), state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: 40}, messageWith("m1", ref('a')))
	s, _ = apply(s, state.ImageShown{Ref: ref('a'), ID: 40, Cols: 4, Rows: 2, CellWidth: 10, CellHeight: 20},
		state.ImageAttached{Image: stored("a")})
	s, _ = apply(s, state.ImageShown{Ref: ref('a'), Thumb: true, ID: 41, Cols: 6, Rows: 3, CellWidth: 10, CellHeight: 20})
	_, shown := s.Graphics.Image(ref('a'))
	require.True(t, shown)

	g := s.Graphics.Thumbs()
	_, shown = g.Image(ref('a'))
	assert.False(t, shown, "not the session's message image")
	_, shown = g.Thumb(ref('a'))
	assert.True(t, shown, "the draft's thumbnail")
	_, shown = s.Graphics.Image(ref('a'))
	assert.True(t, shown, "the session's graphics stay whole")
}
