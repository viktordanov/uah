package citations_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/citations"
)

func TestStrip(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"none", "plain text", "plain text"},
		{"at the end", "Done. citeturn2view0", "Done."},
		{"before a period", "It works citeturn0search1turn0search4.", "It works."},
		{"mid sentence", "See citeturn1view0 the docs", "See the docs"},
		{"file citation", "Per the filefileciteturn0file0, yes", "Per the file, yes"},
		{"streaming, not closed yet", "Almost citetur", "Almost "},
		{"stray marks", "abc", "abc"},
		{"two", "A citex and B citey.", "A and B."},
	} {
		assert.Equal(t, tc.want, citations.Strip(tc.in), tc.name)
	}
}

// TestStripMatchesTheRuneScan: Strip strips a valid text as the scan it
// replaced did, rune by rune with strings.Map.
func TestStripMatchesTheRuneScan(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		text := randomText(rng, rng.IntN(40))
		require.Equal(t, runeScan(text), citations.Strip(text), "%q", text)
	}
}

// TestStreamMatchesStrip: a Stream fed a text as it grows, cut at any
// byte, even inside a marker or another rune, strips each step as Strip
// does the whole, and a text that does not continue the last starts over.
func TestStreamMatchesStrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	var s citations.Stream
	for range 3000 {
		text := randomText(rng, rng.IntN(60))
		for end := 0; end <= len(text); end += 1 + rng.IntN(4) {
			require.Equal(t, citations.Strip(text[:end]), s.Strip(text[:end]), "%q", text[:end])
		}
		require.Equal(t, citations.Strip(text), s.Strip(text), "%q", text)
	}
}

// TestStreamMatchesStripAfterAnEdit: a text that keeps the last one's
// start and changes after it, as when a stream is cut back and goes on
// differently, strips as Strip does, though the space before a citation
// can depend on what follows the citations after it.
func TestStreamMatchesStripAfterAnEdit(t *testing.T) {
	cite := string(citations.Start) + "cite" + string(citations.End)
	var s citations.Stream
	s.Strip("A " + cite + cite + "y")
	require.Equal(t, "A.", s.Strip("A "+cite+"."))

	rng := rand.New(rand.NewPCG(5, 6))
	last := ""
	for range 20000 {
		text := last[:rng.IntN(len(last)+1)] + randomText(rng, rng.IntN(8))
		require.Equal(t, citations.Strip(text), s.Strip(text), "%q after %q", text, last)
		last = text
		if len(last) > 200 {
			last = ""
		}
	}
}

func randomText(rng *rand.Rand, n int) string {
	parts := []string{"a", "b", " ", " ", ".", ",", ")", "\n", "é", "世", "😀",
		string(citations.Start), string(citations.End), string(citations.Sep), "", "cite", "turn0"}
	var b strings.Builder
	for range n {
		b.WriteString(parts[rng.IntN(len(parts))])
	}

	return b.String()
}

// runeScan is Strip before it searched bytes and kept its place.
func runeScan(text string) string {
	if !strings.ContainsAny(text, string([]rune{citations.Start, citations.End, citations.Sep})) {
		return text
	}
	drop := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == citations.Start || r == citations.End || r == citations.Sep {
				return -1
			}

			return r
		}, s)
	}
	var b strings.Builder
	rest := text
	for {
		i := strings.IndexRune(rest, citations.Start)
		if i < 0 {
			b.WriteString(drop(rest))

			break
		}
		b.WriteString(drop(rest[:i]))
		rest = rest[i+len(string(citations.Start)):]
		j := strings.IndexRune(rest, citations.End)
		if j < 0 {
			break
		}
		rest = rest[j+len(string(citations.End)):]
		if strings.HasSuffix(b.String(), " ") && (rest == "" || strings.ContainsAny(rest[:1], " .,;:!?)\n")) {
			s := strings.TrimSuffix(b.String(), " ")
			b.Reset()
			b.WriteString(s)
		}
	}

	return b.String()
}

// BenchmarkStreamCited strips a 16 kB answer with a citation in each of
// its 40 paragraphs as it streams, a piece at a time: the whole text each
// time, rune by rune as before (runes) or as Strip does, or on from the
// last text's mark (Stream).
func BenchmarkStreamCited(b *testing.B) {
	var answer strings.Builder
	var ends []int // where each piece ends
	for p := range 40 {
		for w := range 20 {
			fmt.Fprintf(&answer, "word%d and more ", w)
			ends = append(ends, answer.Len())
		}
		fmt.Fprintf(&answer, "done %sciteturn%dsearch0%s.\n\n", string(citations.Start), p, string(citations.End))
		ends = append(ends, answer.Len())
	}
	text := answer.String()
	for _, name := range []string{"runes", "strip", "stream"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var s citations.Stream
				for _, end := range ends {
					switch name {
					case "runes":
						runeScan(text[:end])
					case "strip":
						citations.Strip(text[:end])
					default:
						s.Strip(text[:end])
					}
				}
			}
		})
	}
}
