package render

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Images in the transcript are kitty's Unicode placeholders: each cell of
// an image is U+10EEEE with two diacritics, its row and its column in the
// image, in a foreground colour whose 24 bits are the image's ID. The
// terminal draws the part of the image the cell names, so the cells are
// text to everything else: the line renderer scrolls, clips, and erases
// them as any other, and an image cut by the window's edge or the peek
// overlay shows only the cells left. Every cell carries both diacritics,
// so a cut never leaves a cell that counts on the one before it.

// imageIndent is where an image starts in your message's band, under the
// text after the λ.
const imageIndent = "  "

// setGraphics keeps the images the terminal shows, for this frame.
func (st *Styles) setGraphics(s state.State) { st.graphics = s.Graphics }

// imageLines are the rows of a message's images the terminal shows, each
// image after a band row, or nil when it shows none.
func (st *Styles) imageLines(raw string, w int) []string {
	if !st.graphics.On || !strings.Contains(raw, "<uah-image ") {
		return nil
	}
	_, imgs := images.Split(raw)
	var out []string
	for _, img := range imgs {
		shown, ok := st.graphics.Image(img.Ref)
		if !ok {
			continue
		}
		cols := min(shown.Cols, w-len(imageIndent))
		if cols <= 0 {
			continue
		}
		for r := range shown.Rows {
			out = append(out, st.band(imageIndent+placeholderRow(shown.ID, r, cols), w))
		}
		out = append(out, st.band("", w))
	}

	return out
}

// placeholderRow is row r of image id, cols cells wide.
func placeholderRow(id uint32, r, cols int) string {
	var b strings.Builder
	b.WriteString("\x1b[38;2;")
	b.WriteString(strconv.Itoa(int(id>>16) & 0xff))
	b.WriteByte(';')
	b.WriteString(strconv.Itoa(int(id>>8) & 0xff))
	b.WriteByte(';')
	b.WriteString(strconv.Itoa(int(id) & 0xff))
	b.WriteByte('m')
	row := kitty.Diacritic(r)
	for c := range cols {
		b.WriteRune(kitty.Placeholder)
		b.WriteRune(row)
		b.WriteRune(kitty.Diacritic(c))
	}
	b.WriteString("\x1b[39m")

	return b.String()
}

// isImageRow reports whether a drawn line is an image's row (imageLines):
// the indent, the ID's colour, and a placeholder cell of the image's first
// column, so text that holds U+10EEEE is not one. The passes that restyle
// lines (fading, the selection, a search's matches) leave such a line as
// it is, since its colour is the image's ID, and a copy leaves it out.
func isImageRow(line string) bool {
	return strings.ContainsRune(line, kitty.Placeholder) && imageRowRE.MatchString(line)
}

// imageRowRE is the start of an image's row.
var imageRowRE = regexp.MustCompile(imageIndent + `\x1b\[38;2;\d+;\d+;\d+m\x{10EEEE}\p{Mn}` + string(kitty.Diacritic(0)))

// imageRowOrAfter reports whether line l shows part of an image, or is the
// blank band row an image ends with.
func imageRowOrAfter(lines []string, l int) bool {
	return isImageRow(lines[l]) || (l > 0 && isImageRow(lines[l-1]) && strings.TrimSpace(ansi.Strip(lines[l])) == "")
}
