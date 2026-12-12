package term

import (
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/colorprofile"
	"golang.org/x/sys/unix"
)

// GraphicsMsg tells the model that the terminal draws images, and how
// large a cell is. The program sends it after the first WindowSizeMsg when
// the terminal supports kitty's graphics protocol with Unicode
// placeholders, and again after a resize that changed the cell's size;
// a terminal without that support never gets one.
//
// An image then takes cells of text: the model sends it once with
// PutImage as a virtual placement, and draws U+10EEEE placeholder cells
// whose foreground colour is the image's ID wherever it should show (see
// docs/ledger/169-inline-images/research.md). The line renderer moves,
// clips, and erases those cells as any other text, so no image needs
// redrawing on a scroll, and none is left behind.
type GraphicsMsg struct {
	// CellWidth and CellHeight are a cell's size in pixels, 0 when the
	// terminal does not report it.
	CellWidth, CellHeight int
}

// ImageMsg asks the loop to send Seq, the sequences that transmit the image
// ID and place it virtually, to the terminal between two frames, and then
// to hand Then to the model (nil: nothing). The program keeps the last Seq
// of each ID: it sends them again when it takes the terminal back after
// Exec, and deletes every image it sent when it leaves the terminal, on
// every path (a quit, a signal, a panic), so none outlives the program. A
// terminal that draws no images gets nothing, and the model still gets
// Then. When the write fails, the image is not kept, and the model gets
// Failed in place of Then if it is set.
type ImageMsg struct {
	ID     uint32
	Seq    string
	Then   Msg
	Failed func(error) Msg
}

// PutImage is the message that sends an image (ImageMsg).
func PutImage(id uint32, seq string, then Msg) Msg {
	return ImageMsg{ID: id, Seq: seq, Then: then}
}

// PutImageOr is PutImage that hands the model failed's message when the
// write fails.
func PutImageOr(id uint32, seq string, then Msg, failed func(error) Msg) Msg {
	return ImageMsg{ID: id, Seq: seq, Then: then, Failed: failed}
}

// dropImagesMsg asks the loop to delete images from the terminal
// (DropImages).
type dropImagesMsg struct{ ids []uint32 }

// DropImages is the message that deletes the images with these IDs from
// the terminal, and forgets them, so they are not sent again after Exec.
func DropImages(ids ...uint32) Msg {
	return dropImagesMsg{ids: ids}
}

// sentImages are the images the program sent: the last sequence of each,
// by ID.
type sentImages map[uint32]string

// ids are the images' IDs in order, so what is written does not depend on
// the map's order.
func (s sentImages) ids() []uint32 {
	ids := make([]uint32, 0, len(s))
	for id := range s {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	return ids
}

// replay is every image's sequence, sent again after the terminal was
// released: the images went with the alt screen.
func (s sentImages) replay() string {
	var b strings.Builder
	for _, id := range s.ids() {
		b.WriteString(s[id])
	}

	return b.String()
}

// deletes deletes every image sent (deleteImages).
func (s sentImages) deletes() string {
	return deleteImages(s.ids())
}

// drop forgets the images with these IDs that were sent, and is the
// sequence that deletes them.
func (s sentImages) drop(ids []uint32) string {
	var sent []uint32
	for _, id := range ids {
		if _, ok := s[id]; ok {
			sent = append(sent, id)
			delete(s, id)
		}
	}

	return deleteImages(sent)
}

// deleteImages deletes images, their placements and their data (d=I),
// quietly (q=2).
func deleteImages(ids []uint32) string {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString("\x1b_Ga=d,d=I,i=")
		b.WriteString(strconv.FormatUint(uint64(id), 10))
		b.WriteString(",q=2\x1b\\")
	}

	return b.String()
}

// placeholdersFor reports whether the terminal draws kitty's Unicode
// placeholders, from its environment as Codex decides (codex-rs/tui/src/
// terminal_capabilities/images.rs): kitty (TERM xterm-kitty or
// KITTY_WINDOW_ID), Ghostty (TERM xterm-ghostty or TERM_PROGRAM ghostty),
// and iTerm2 from 3.6 (TERM_PROGRAM iTerm.app with TERM_PROGRAM_VERSION,
// or LC_TERMINAL iTerm2 with LC_TERMINAL_VERSION, which ssh passes on).
// Never inside tmux, screen, or zellij, which do not pass the image on by
// default. The image's ID is a 24-bit colour, so the profile must be true
// colour: a downsampled colour, or none with NO_COLOR, names another image.
func placeholdersFor(env []string, profile colorprofile.Profile) bool {
	if profile < colorprofile.TrueColor || multiplexed(env) || hasEnv(env, "ZELLIJ") {
		return false
	}
	termType := strings.ToLower(lookupEnv(env, "TERM"))
	prog := lookupEnv(env, "TERM_PROGRAM")
	switch strings.ToLower(prog) {
	case "ghostty":
		return true
	case "iterm.app":
		return versionAtLeast(lookupEnv(env, "TERM_PROGRAM_VERSION"), 3, 6)
	case "", "kitty":
	default:
		// Another terminal, which may have inherited kitty's variables
		// from the program that started it.
		return false
	}
	if lookupEnv(env, "LC_TERMINAL") == "iTerm2" {
		return versionAtLeast(lookupEnv(env, "LC_TERMINAL_VERSION"), 3, 6)
	}

	return strings.Contains(termType, "kitty") || strings.Contains(termType, "ghostty") || hasEnv(env, "KITTY_WINDOW_ID")
}

// versionAtLeast reports whether a dotted version is at least major.minor.
func versionAtLeast(v string, major, minor int) bool {
	parts := strings.SplitN(v, ".", 3)
	m, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	n := 0
	if len(parts) > 1 {
		digits := parts[1] // "7beta2" is 7
		if end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
			digits = digits[:end]
		}
		if n, err = strconv.Atoi(digits); err != nil {
			return false
		}
	}

	return m > major || (m == major && n >= minor)
}

// maxCellPixels bounds a cell's reported size, as Codex does, and
// maxCellSide each of its sides, so a malformed report cannot ask for an
// enormous image.
const (
	maxCellPixels = 65_536
	maxCellSide   = 1_024
)

// cellSize reads a cell's size in pixels from the terminal's window size
// (TIOCGWINSZ), as Codex does; 0, 0 when the terminal does not fill in its
// pixels.
func cellSize(fd uintptr) (w, h int) {
	ws, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ) //nolint:gosec // a descriptor fits an int
	if err != nil || ws.Col == 0 || ws.Row == 0 {
		return 0, 0
	}
	w, h = int(ws.Xpixel)/int(ws.Col), int(ws.Ypixel)/int(ws.Row)
	if w <= 0 || h <= 0 || w > maxCellSide || h > maxCellSide || w*h > maxCellPixels {
		return 0, 0
	}

	return w, h
}

// graphics is what the terminal draws beyond text: ok when it shows images
// with placeholders, and the cell's size.
func (t *terminal) graphics() (GraphicsMsg, bool) {
	if t.testGraphics != nil {
		return *t.testGraphics, true
	}
	if !t.tty || !placeholdersFor(t.env, t.profile) {
		return GraphicsMsg{}, false
	}
	w, h := cellSize(t.outFd)

	return GraphicsMsg{CellWidth: w, CellHeight: h}, true
}

// putImage writes an image's sequences between frames and keeps them, then
// hands the model its message. A terminal without images gets nothing.
func (p *Program) putImage(msg ImageMsg) {
	if p.graphicsOK && msg.Seq != "" {
		if err := p.term.write(msg.Seq); err != nil {
			if msg.Failed != nil {
				p.handle(msg.Failed(err))

				return
			}
		} else {
			if p.images == nil {
				p.images = sentImages{}
			}
			p.images[msg.ID] = msg.Seq
		}
	}
	if msg.Then != nil {
		p.handle(msg.Then)
	}
}

// dropImages deletes images the transcript no longer has.
func (p *Program) dropImages(msg dropImagesMsg) {
	if seq := p.images.drop(msg.ids); seq != "" {
		_ = p.term.write(seq)
	}
}

// regraph reads the cell's size again after a resize, or a change of the
// font's size that keeps the grid, and tells the model when it changed.
func (p *Program) regraph() {
	if !p.graphicsOK {
		return
	}
	g, ok := p.term.graphics()
	if !ok || g == p.graphics {
		return
	}
	p.graphics = g
	p.update(g)
}
