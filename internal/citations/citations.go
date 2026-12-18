// Package citations removes the citation markers OpenAI models write into
// their text after a web search, such as "citeturn2view0":
// private-use characters that a client turns into links to the sources.
// uah has no source to link to, so it hides them, where they would
// otherwise show as stray symbols and "citeturn2view0".
package citations

import (
	"strings"
	"unicode/utf8"
)

// The markers: a citation starts with Start, its kind and each reference
// follow Sep, and End closes it.
const (
	Start = ''
	End   = ''
	Sep   = ''
)

// markPrefix is the first two bytes of each marker's UTF-8 encoding
// (U+E200 to U+E202): a text without them has no marker, which a byte
// search finds much faster than a search for any of three runes.
const markPrefix = "\xee\x88"

// Strip returns text without its citation markers: each span from Start
// to End goes, and so does a Start whose End has not arrived yet, as
// while an answer streams. A space left doubled before punctuation or
// another space by a removed span is dropped too.
func Strip(text string) string {
	if !strings.Contains(text, markPrefix) {
		return text
	}
	out, _ := strip(make([]byte, 0, len(text)), text, mark{})

	return string(out)
}

// Stream strips a text that grows, as an answer does while it streams:
// when the text continues the last one, it strips only what follows the
// point the last one was stripped to for good. Its zero value is ready.
type Stream struct {
	src  string // the last text
	keep mark   // how far src was stripped for good
	out  []byte // src stripped
}

// mark is a point stripping can go on from: the text's offset, the
// output's length there, and the output's last byte there, which the span
// after the point can drop (a space before punctuation) and the text
// after the span then overwrites.
type mark struct {
	in, out int
	last    byte
}

// Strip returns Strip(text), stripping again only what follows the last
// text's mark when text starts as the last text did, to the mark's byte.
func (s *Stream) Strip(text string) string {
	if !strings.Contains(text, markPrefix) {
		s.src, s.keep, s.out = text, mark{}, s.out[:0]

		return text
	}
	// A span just before the mark kept or dropped the space before it by
	// the byte at the mark, so that byte must be the same too.
	from := s.keep
	if n := from.in + 1; from.in > 0 && (n > len(text) || n > len(s.src) || text[:n] != s.src[:n]) {
		from = mark{}
	}
	out, keep := strip(s.out[:0], text, from)
	s.src, s.keep, s.out = text, keep, out

	return string(out)
}

// strip strips text from the mark from, where buf's first from.out bytes
// hold text[:from.in] stripped, and appends the rest. It returns the
// output and the last mark that a longer text starting with this one
// strips the same up to.
func strip(buf []byte, text string, from mark) ([]byte, mark) {
	out := buf[:from.out]
	if from.out > 0 {
		out[from.out-1] = from.last
	}
	keep := from
	at := func(in int) mark {
		m := mark{in: in, out: len(out)}
		if len(out) > 0 {
			m.last = out[len(out)-1]
		}

		return m
	}
	pos := from.in
	for {
		i := strings.IndexRune(text[pos:], Start)
		if i < 0 {
			// More text can complete a marker cut at the end, so the mark
			// stays a rune's full length short of the end, on a rune's
			// first byte.
			tail := text[pos:]
			cut := len(tail) - utf8.UTFMax
			for cut > 0 && !utf8.RuneStart(tail[cut]) {
				cut--
			}
			if cut > 0 {
				out = dropMarks(out, tail[:cut])
				keep = at(pos + cut)
				tail = tail[cut:]
			}
			out = dropMarks(out, tail)

			break
		}
		out = dropMarks(out, text[pos:pos+i])
		pos += i
		keep = at(pos) // before a span, which reads the same with more text
		pos += len(string(Start))
		j := strings.IndexRune(text[pos:], End)
		if j < 0 {
			break // still streaming: its end comes later
		}
		pos += j + len(string(End))
		if len(out) > 0 && out[len(out)-1] == ' ' && (pos == len(text) || strings.IndexByte(" .,;:!?)\n", text[pos]) >= 0) {
			out = out[:len(out)-1]
		}
	}

	return out, keep
}

// dropMarks appends s to out without the stray markers outside a span. It
// keeps every other byte as it is, invalid UTF-8 too, so the output does
// not depend on where the text was cut into pieces.
func dropMarks(out []byte, s string) []byte {
	for {
		i := strings.Index(s, markPrefix)
		if i < 0 {
			return append(out, s...)
		}
		// Start, End and Sep share their first two bytes.
		if i+2 < len(s) && s[i+2] >= 0x80 && s[i+2] <= 0x82 {
			out, s = append(out, s[:i]...), s[i+3:]
		} else {
			out, s = append(out, s[:i+2]...), s[i+2:]
		}
	}
}
