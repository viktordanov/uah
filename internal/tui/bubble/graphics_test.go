package bubble_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi/kitty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/images/clipboard"
	"github.com/viktordanov/uah/internal/tui/bubble"
	"github.com/viktordanov/uah/internal/tui/term"
)

// A terminal that draws images (term.GraphicsMsg, cells 10x20 pixels) and
// a clipboard with a 1280x800 PNG.
const cellW, cellH = 10, 20

var placementRE = regexp.MustCompile(`^\x1b_Gf=100,q=2,i=(\d+),U=1,C=1,c=(\d+),r=(\d+),a=T(,m=1)?;`)

// placement is what an image's sequence asks of the terminal: its ID and
// cells. Every chunk is quiet, so no answer comes back as input.
func placement(t *testing.T, msg term.ImageMsg) (id uint32, cols, rows int) {
	t.Helper()
	m := placementRE.FindStringSubmatch(msg.Seq)
	require.NotNil(t, m, "a transmission with a virtual placement: %.80q", msg.Seq)
	_, err := fmt.Sscan(m[1]+" "+m[2]+" "+m[3], &id, &cols, &rows)
	require.NoError(t, err)
	assert.Equal(t, msg.ID, id)
	chunks := strings.Split(msg.Seq, "\x1b\\")
	assert.Empty(t, chunks[len(chunks)-1], "nothing after the last chunk")
	if m[4] == "" {
		assert.Len(t, chunks, 2, "one chunk")

		return id, cols, rows
	}
	for _, c := range chunks[1 : len(chunks)-2] {
		assert.True(t, strings.HasPrefix(c, "\x1b_Gq=2,m=1;"), "a later chunk: %.30q", c)
	}
	assert.True(t, strings.HasPrefix(chunks[len(chunks)-2], "\x1b_Gq=2,m=0;"), "the last chunk ends it")

	return id, cols, rows
}

// rowsOf counts the window's rows that show image id.
func rowsOf(view string, id uint32) int {
	colour := fmt.Sprintf("\x1b[38;2;%d;%d;%dm%c", id>>16&0xff, id>>8&0xff, id&0xff, kitty.Placeholder)
	n := 0
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, colour) {
			n++
		}
	}

	return n
}

// previews are the images sent for the transcript, without the composer's
// thumbnails (tiles of 6x3 cells).
func previews(t *testing.T, dr *driver) []term.ImageMsg {
	t.Helper()
	var out []term.ImageMsg
	for _, img := range dr.images {
		if _, cols, rows := placement(t, img); cols != 6 || rows != 3 {
			out = append(out, img)
		}
	}

	return out
}

// dropped reports whether the terminal was told to delete image id alone.
func dropped(dr *driver, id uint32) bool {
	return slices.ContainsFunc(dr.drops, func(m term.Msg) bool { return assert.ObjectsAreEqual(term.DropImages(id), m) })
}

func bigImageDeps(t *testing.T) bubble.Deps {
	t.Helper()
	d, _, _ := imageDeps(t)
	d.Clipboard = fakeClipboard{content: clipboard.Content{Data: pngBytes(t, 1280, 800)}}

	return d
}

// sendImage pastes the clipboard's image, sends it with text, and waits
// for the answer.
func sendImage(dr *driver) {
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })
	dr.key('v', term.ModCtrl)
	dr.waitFor("λ [Image #1]")
	dr.typeText("what is this?")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("• an image")
}

// TestTUI_ImageInTheTranscript: on a terminal that draws images, the image
// you send goes to the terminal once, sized in its cells, and your
// message draws its placeholder cells under its text; a narrower window
// places it again in fewer cells.
func TestTUI_ImageInTheTranscript(t *testing.T) {
	dr := start(t, bigImageDeps(t))
	dr.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: cellH})
	sendImage(dr)
	dr.until("the image is sent", func() bool { return len(previews(t, dr)) == 1 })
	id, cols, rows := placement(t, previews(t, dr)[0])
	assert.Equal(t, [2]int{48, 15}, [2]int{cols, rows}, "480x300 pixels in cells of 10x20")
	dr.until("the image shows", func() bool { return rowsOf(dr.m.View().Content, id) > 0 })
	assert.Contains(t, dr.view(), "λ [Image #1] what is this?", "the text keeps its placeholder")
	assert.LessOrEqual(t, rowsOf(dr.m.View().Content, id), rows)

	dr.send(term.WindowSizeMsg{Width: 40, Height: 30})
	dr.until("placed again", func() bool { return len(previews(t, dr)) == 2 })
	id2, cols, rows := placement(t, previews(t, dr)[1])
	assert.Equal(t, id, id2, "the same image")
	assert.Equal(t, [2]int{36, 12}, [2]int{cols, rows}, "the window's 40 cells less 4")

	dr.send(term.WindowSizeMsg{Width: 40, Height: 20})
	dr.pump(50e6)
	assert.Len(t, previews(t, dr), 2, "a height change places nothing again")

	dr.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: 19})
	dr.until("sent for the new cell", func() bool { return len(previews(t, dr)) == 3 })
	_, cols, rows = placement(t, previews(t, dr)[2])
	assert.Equal(t, [2]int{36, 12}, [2]int{cols, rows}, "the same cells, padded for the new cell's pixels")
}

// TestTUI_NewSessionDropsImages: the images of a transcript that leaves
// are deleted from the terminal.
func TestTUI_NewSessionDropsImages(t *testing.T) {
	dr := start(t, bigImageDeps(t))
	dr.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: cellH})
	sendImage(dr)
	dr.until("the image is sent", func() bool { return len(previews(t, dr)) == 1 })
	id, _, _ := placement(t, previews(t, dr)[0])
	dr.waitIdle()
	dr.typeText("/new")
	dr.key(term.KeyEnter, 0)
	dr.until("the image is deleted", func() bool { return dropped(dr, id) })
	assert.Zero(t, rowsOf(dr.m.View().Content, id))
}

// TestTUI_PastedImageThumbnail: an image pasted into the composer shows
// above the draft as a tile of 6x3 cells, sent before anything else, and
// leaves the terminal once the message is sent.
func TestTUI_PastedImageThumbnail(t *testing.T) {
	dr := start(t, bigImageDeps(t))
	dr.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: cellH})
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })
	dr.key('v', term.ModCtrl)
	dr.waitFor("λ [Image #1]")
	dr.until("the tile is sent", func() bool { return len(dr.images) == 1 })
	id, cols, rows := placement(t, dr.images[0])
	assert.Equal(t, [2]int{6, 3}, [2]int{cols, rows})
	dr.until("the tile shows", func() bool { return rowsOf(dr.m.View().Content, id) == 3 })
	lines := strings.Split(dr.m.View().Content, "\n")
	tile := slices.IndexFunc(lines, func(l string) bool { return rowsOf(l, id) > 0 })
	draft := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "[Image #1]") })
	assert.Equal(t, tile+4, draft, "three tile rows and a band row above the draft")

	dr.typeText("what is this?")
	dr.key(term.KeyEnter, 0)
	dr.waitFor("• an image")
	dr.until("the tile is deleted", func() bool { return dropped(dr, id) })
	assert.Zero(t, rowsOf(dr.m.View().Content, id))
}

// TestTUI_ThumbnailLeavesWithItsLabel: deleting the image's label from
// the draft deletes its thumbnail, before any send.
func TestTUI_ThumbnailLeavesWithItsLabel(t *testing.T) {
	dr := start(t, bigImageDeps(t))
	dr.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: cellH})
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })
	dr.key('v', term.ModCtrl)
	dr.waitFor("λ [Image #1]")
	dr.until("the tile is sent", func() bool { return len(dr.images) == 1 })
	id, _, _ := placement(t, dr.images[0])
	dr.until("the tile shows", func() bool { return rowsOf(dr.m.View().Content, id) == 3 })

	dr.key(term.KeyBackspace, 0) // the space after it
	dr.key(term.KeyBackspace, 0) // the whole placeholder
	dr.until("the tile is deleted", func() bool { return dropped(dr, id) })
	assert.Zero(t, rowsOf(dr.m.View().Content, id))
	assert.NotContains(t, dr.view(), "[Image #1]")
}

// TestTUI_ThumbnailThatFailsToWrite: a tile the terminal could not take
// is not drawn, and its label shows in its place.
func TestTUI_ThumbnailThatFailsToWrite(t *testing.T) {
	dr := start(t, bigImageDeps(t))
	dr.failImages = true
	dr.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: cellH})
	dr.until("the session is open", func() bool { return dr.m.(bubble.Model).Exit().SessionID != "" })
	dr.key('v', term.ModCtrl)
	dr.waitFor("λ [Image #1]")
	dr.until("the tile is sent", func() bool { return len(dr.images) == 1 })
	id, _, _ := placement(t, dr.images[0])
	dr.pump(50e6)
	assert.Zero(t, rowsOf(dr.m.View().Content, id))
}

// TestTUI_NoImageWithoutGraphics: a terminal that does not draw images
// gets none, and your message shows its text placeholder only.
func TestTUI_NoImageWithoutGraphics(t *testing.T) {
	dr := start(t, bigImageDeps(t))
	sendImage(dr)
	dr.pump(50e6)
	assert.Empty(t, dr.images)
	assert.NotContains(t, dr.m.View().Content, string(kitty.Placeholder))
	assert.Contains(t, dr.view(), "λ [Image #1] what is this?")
}

// TestTUI_ResumedImagesShow: resuming a session in a terminal that draws
// images sends the images of its saved messages too.
func TestTUI_ResumedImagesShow(t *testing.T) {
	d := bigImageDeps(t)
	dr := start(t, d)
	sendImage(dr)
	id := dr.m.(bubble.Model).Exit().SessionID
	dr.waitIdle()
	dr.key('c', term.ModCtrl)
	dr.key('c', term.ModCtrl)
	dr.waitQuit()

	d.SessionID = id
	again := start(t, d)
	again.send(term.GraphicsMsg{CellWidth: cellW, CellHeight: cellH})
	again.waitFor("λ [Image #1] what is this?")
	again.until("the image is sent", func() bool { return len(previews(t, again)) == 1 })
	img, _, _ := placement(t, previews(t, again)[0])
	again.until("the image shows", func() bool { return rowsOf(again.m.View().Content, img) > 0 })
}
