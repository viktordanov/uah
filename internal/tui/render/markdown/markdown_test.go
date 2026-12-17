package markdown

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite golden files")

// tag is a style drawn with an SGR code of its own, which goldens show as
// <name>…</>: widths, wrapping, and resets stay those of real styles.
type tag struct{ name, code string }

func (t tag) Render(s ...string) string {
	return "\x1b[" + t.code + "m" + strings.Join(s, " ") + "\x1b[m"
}

var (
	tagged = []tag{
		{"b", "1"}, {"i", "3"}, {"s", "9"}, {"c", "36"}, {"d", "2"}, {"h", "4"}, {"th", "7"}, {"strong", "21"},
		{"h1", "53"}, {"h2", "51"},
		{"note", "94"}, {"tip", "92"}, {"important", "95"}, {"warning", "93"}, {"caution", "91"},
	}
	shows = func() *strings.Replacer {
		pairs := []string{"\x1b[m", "</>"}
		for _, t := range tagged {
			pairs = append(pairs, "\x1b["+t.code+"m", "<"+t.name+">")
		}

		return strings.NewReplacer(pairs...)
	}()
)

// shown is a line as goldens show it: tags and hyperlinks readable (<a
// URI>…</a>), other escapes gone.
func shown(line string) string {
	line = hyperlink.ReplaceAllStringFunc(line, func(seq string) string {
		if seq == LinkClose {
			return "</a>"
		}
		if uri := hyperlink.FindStringSubmatch(seq)[1]; uri != "" {
			return "<a " + uri + ">"
		}

		return seq
	})

	return ansi.Strip(shows.Replace(line))
}

// testStyles draw with tags, and the band as ░ up to the width: ▒ for an
// added diff line and ▓ for a removed one.
func testStyles() Styles {
	return Styles{
		Bold: tagged[0], Italic: tagged[1], Strike: tagged[2], Code: tagged[3], Dim: tagged[4],
		H1: tagged[8], H2: tagged[9], Heading: tagged[5], TableHeader: tagged[6],
		Band: padded("░"), Added: padded("▒"), Removed: padded("▓"),
		Alerts: map[string]Style{
			"NOTE": tagged[10], "TIP": tagged[11], "IMPORTANT": tagged[12], "WARNING": tagged[13], "CAUTION": tagged[14],
		},
	}
}

// padded draws a line padded to the width with fill.
func padded(fill string) func(string, int) string {
	return func(line string, w int) string {
		return ansi.Truncate(line, w, "") + strings.Repeat(fill, max(w-ansi.StringWidth(line), 0))
	}
}

// fixtures are the documents in testdata, by name.
var fixtures = []string{"inline", "headings", "lists", "quotes", "alerts", "code", "diff", "table", "html", "refs", "weblinks"}

// linkedFixtures are drawn with web links on.
var linkedFixtures = map[string]bool{"weblinks": true}

func fixture(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name+".md"))
	require.NoError(t, err)

	return string(b)
}

func TestGoldens(t *testing.T) {
	t.Parallel()
	widths := map[string][]int{"table": {80, 50, 34, 20}, "weblinks": {80, 40, 24}}
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			var b strings.Builder
			for _, w := range cmpOr(widths[name], []int{80, 40, 20}) {
				fmt.Fprintf(&b, "== width %d ==\n", w)
				r := New(testStyles())
				r.SetLinks(linkedFixtures[name])
				for _, l := range r.Render(fixture(t, name), w, "● ", "  ") {
					b.WriteString(strings.TrimRight(shown(l), " ") + "\n")
				}
			}
			golden(t, name, b.String())
		})
	}
}

func cmpOr(a, b []int) []int {
	if a != nil {
		return a
	}

	return b
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "run go test ./internal/tui/render/markdown -update")
	assert.Equal(t, string(want), got)
}

func TestLinesFitTheWidth(t *testing.T) {
	t.Parallel()
	for _, name := range fixtures {
		for _, w := range []int{80, 40, 24} {
			for _, l := range New(testStyles()).Render(fixture(t, name), w, "", "") {
				assert.LessOrEqual(t, ansi.StringWidth(l), w, "%s at %d: %q", name, w, shown(l))
			}
		}
	}
}

func TestEmptyTextIsTheFirstPrefix(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"● "}, New(testStyles()).Render("", 40, "● ", "  "))
	assert.Equal(t, []string{"● "}, New(testStyles()).Render("\n\n", 40, "● ", "  "))
}

func TestHighlightsKnownLanguagesOnly(t *testing.T) {
	t.Parallel()
	st := testStyles()
	st.CodeStyle = codeStyle(t)
	r := New(st)
	gofence := r.Render("```go\nfunc main() {}\n```", 40, "", "")
	assert.Contains(t, gofence[0], "\x1b[", "go is highlighted")
	for _, src := range []string{"```\nfunc main() {}\n```", "```nosuchlanguage\nfunc main() {}\n```"} {
		got := r.Render(src, 40, "", "")
		assert.True(t, strings.HasPrefix(shown(got[0]), " <c>func main() {}</>"), "%s: %q", src, shown(got[0]))
	}
}

func TestHighlightingIsCached(t *testing.T) {
	t.Parallel()
	st := testStyles()
	st.CodeStyle = codeStyle(t)
	r := New(st)
	code := "```go\nfunc main() {}\n```"
	r.Render(code, 40, "", "")
	r.Render(code, 60, "", "")
	r.Render("text\n\n"+code, 40, "", "")
	assert.Len(t, r.code.lines, 1, "one block, highlighted once for every width and place")
	assert.Len(t, r.code.lexers, 1)
}

func TestIndentedFenceAtEOF(t *testing.T) {
	// Goldmark can represent the indentation after a newline as an
	// empty segment. There is no synthetic newline to trim from it.
	r := New(testStyles())
	for _, draw := range []func(string, int, string, string) []string{r.RenderStreaming, r.Render} {
		want := draw(" ~~~\n", 40, "● ", "  ")
		require.Len(t, want, 1)
		require.Equal(t, want, draw(" ~~~\n ", 40, "● ", "  "))
	}
}

func TestOpenFenceKeepsOnlyCompleteRows(t *testing.T) {
	t.Parallel()
	st := testStyles()
	st.CodeStyle = codeStyle(t)
	draws, band := 0, st.Band
	st.Band = func(line string, w int) string {
		draws++

		return band(line, w)
	}
	r := New(st)
	head := "~~~go\nfunc main() {\n\tx := 1\n"
	for _, tail := range []string{"p", "pr", "pri", "prin"} {
		lines := r.RenderStreaming(head+tail, 40, "", "")
		assert.Contains(t, shown(lines[2]), "<c>"+tail+"</>")
	}
	assert.Equal(t, 6, draws, "two complete lines once and each partial line")
	assert.Empty(t, r.code.lines, "no partial line or block in the highlight cache")

	src := head + "print(x)\n}\n"
	r.RenderStreaming(src, 40, "", "")
	assert.Equal(t, 8, draws, "only the two new complete lines")
	assert.Empty(t, r.code.lines, "open even after a newline")

	partial := r.RenderStreaming(src+"~~", 40, "", "")
	closed := src + "~~~"
	got := r.RenderStreaming(closed, 40, "", "")
	require.Len(t, partial, len(got)+1, "the last partial line became the closing fence")
	assert.Contains(t, partial[len(got)], "~~", "earlier frames stay unchanged")
	out := r.docs[0].out
	for _, row := range out[len(out):cap(out)] {
		assert.Empty(t, row, "a shorter layout releases rows outside its length")
	}
	assert.Equal(t, New(st).Render(closed, 40, "", ""), got, "highlight on closure while still streaming")
	assert.Empty(t, r.docs[0].preview, "closure releases the preview rows")
	assert.Len(t, r.code.lines, 1)
	assert.Contains(t, r.code.lines, codeKey{"go", "func main() {\n\tx := 1\nprint(x)\n}"})
}

func TestStreamingCodeMatchesFreshAfterEveryChange(t *testing.T) {
	t.Parallel()
	st := testStyles()
	st.CodeStyle = codeStyle(t)
	for _, src := range []string{
		"See [code][ref]\n\n> ~~~go\n> var x = 1\n> ~~~\n\n[ref]: https://example.net\n\n~~~go\n\tprintln(\"三\")\n~~~",
		"~~~~go\nvar answer = `first\n~~~\nsecond`\n~~~~\n\nnext",
		"> ~~~go\n> func hello() {\n> \tprintln(42)\n> }\n> ~~~",
		"- example\n\n  ~~~go\n  var a = true\n  ~~~",
		"[ref]: https://example.com\n\n~~~diff\n-old\n+new\n\n+more\n~~~",
		"~~~go\nfunc hello() {\n~~~\n\n~~~go\nfunc hello() {\n\treturn\n}\n~~~",
	} {
		live, full := New(st), New(st)
		var last, snapshot []string
		for i := range len(src) + 1 {
			w := 40
			if i%7 == 0 {
				w = 16
			}
			full.docs = nil
			want := full.RenderStreaming(src[:i], w, "● ", "  ")
			got := live.RenderStreaming(src[:i], w, "● ", "  ")
			require.Equal(t, want, got, "prefix %q, width %d", src[:i], w)
			require.Equal(t, snapshot, last, "growing the block changed an earlier frame")
			last, snapshot = got, want
		}
		assert.Equal(t, fresh(full, src, 40), live.Render(src, 40, "● ", "  "))
	}
}

func TestOpenFenceFinalizesEvenWhenTextIsUnchanged(t *testing.T) {
	t.Parallel()
	st := testStyles()
	st.CodeStyle = codeStyle(t)
	src := "Done.\n\n~~~go\nvar s = `first\nsecond`"
	r := New(st)
	plain := r.RenderStreaming(src, 40, "", "")
	assert.Empty(t, r.code.lines)
	final := r.Render(src, 40, "", "")
	assert.Equal(t, New(st).Render(src+"\n~~~", 40, "", ""), final, "one lexer pass over the multiline string")
	assert.NotEqual(t, plain, final)
	assert.Equal(t, plain, r.RenderStreaming(src, 40, "", ""), "a later stream can have exactly the same text")
	assert.Len(t, r.code.lines, 1)
}
