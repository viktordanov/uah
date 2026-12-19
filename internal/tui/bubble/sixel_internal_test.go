package bubble

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

func TestScreenshotPeek(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMUX_PANE", "%99")
	t.Setenv("TMUX", "fixture")
	t.Setenv("PATH", dir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\necho '1 16 35 RGB,sixel'\n"), 0700))
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1280, 720))))
	link := state.FileLink{Path: filepath.Join(dir, "screenshot.png")}
	require.NoError(t, os.WriteFile(link.Path, buf.Bytes(), 0600))
	m := New(t.Context(), Deps{FileLinks: state.LinksPeek})
	pageUpdate(&m, term.WindowSizeMsg{Width: 87, Height: 108})
	before := m.View().Content
	next, cmd := m.dispatch(state.OpenLink{Link: link})
	m = next.(Model)
	require.Equal(t, before, m.View().Content, "keep the transcript visible until the image fits")
	pageUpdate(&m, cmd())
	require.Contains(t, m.View().Content, "╭")
	require.Empty(t, m.st.Peek.Note)
	require.Equal(t, 75, m.View().Sixel.Cols) // 1200 pixels fit beyond the text overlay width.
	pic := m.View().Sixel
	next, _ = m.onPeekMouse(term.MouseClickMsg{X: pic.X - 1, Y: pic.Y - 1})
	require.NotNil(t, next.(Model).st.Peek)
	next, _ = m.onPeekMouse(term.MouseClickMsg{X: pic.X, Y: pic.Y - 2})
	require.Nil(t, next.(Model).st.Peek)
	require.Contains(t, m.View().Sixel.Seq, "\x1bP")
	require.NotContains(t, m.View().Content, "\x1bP")
	next, cmd = m.Update(term.WindowSizeMsg{Width: 40, Height: 20})
	m = next.(Model)
	require.Empty(t, m.View().Sixel.Seq)
	require.NotContains(t, m.View().Content, "reading…")
	pageUpdate(&m, cmd())
	require.LessOrEqual(t, m.View().Sixel.Cols, 38)
	require.NotEmpty(t, m.View().Sixel.Seq)
	pageUpdate(&m, term.KeyPressMsg{Code: term.KeyEscape})
	require.Empty(t, m.View().Sixel.Seq)
	require.NotContains(t, m.View().Content, "reading…")
}

func TestScreenshotFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMUX_PANE", "%1")
	t.Setenv("TMUX", "fixture")
	t.Setenv("PATH", dir)
	link := state.FileLink{Path: filepath.Join(dir, "screenshot.png")}
	require.NoError(t, os.WriteFile(link.Path, []byte("\x1bP0;1qraw\x1b\\"), 0600))
	for _, report := range []string{"1 16 35 RGB", "0 16 35 sixel", "1 0 0 sixel", "1 16 35 sixel"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\necho '"+report+"'\n"), 0700))
		got := readScreenshot(t.Context(), link, 87, 108)
		require.Nil(t, got.Picture)
		require.NotContains(t, got.Note, "\x1b")
		require.Contains(t, got.Note, "o open")
	}
}
