package state

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Printable is text with its control characters as U+FFFD, so a path or
// an error that names one cannot send the terminal a command. It suits a
// one-line note; Escaped is for text the user must read exactly.
func Printable(text string) string {
	if !strings.ContainsFunc(text, unicode.IsControl) {
		return text
	}

	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return utf8.RuneError
		}

		return r
	}, text)
}

// Escaped is text the model or a tool wrote, as an approval, a tool line
// or the status line shows it. A control character other than a line
// break or tab shows as its Unicode control picture (ESC as ␛), and a C1
// control or bidirectional override as ⟨U+202E⟩, so none can move the
// cursor, restyle, retitle or reorder what the user reads. Control
// pictures and angle brackets in the text show as ⟨U+…⟩ too, so a shown
// string reads back one way: an escape never looks like written text.
func Escaped(s string) string {
	if !strings.ContainsFunc(s, unprintable) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !unprintable(r):
			b.WriteRune(r)
		case r < 0x20:
			b.WriteRune(0x2400 + r)
		case r == 0x7f:
			b.WriteRune(0x2421)
		default:
			fmt.Fprintf(&b, "⟨U+%04X⟩", r)
		}
	}

	return b.String()
}

func unprintable(r rune) bool {
	switch {
	case r == '\n', r == '\t':
		return false
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true // C0, DEL, C1
	case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true // bidirectional embeddings, overrides, isolates
	case r >= 0x2400 && r <= 0x2426, r == '⟨', r == '⟩':
		return true // what the escapes are written with
	}

	return false
}
