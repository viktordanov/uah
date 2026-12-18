// Package markdown draws the Markdown the model writes as terminal lines,
// in uah's look after Codex's: goldmark parses it with the GFM extensions,
// and a renderer of its own walks the tree. A Renderer keeps the finished
// top-level blocks of what it drew, so a message that grows re-renders only
// its last block. It does no I/O and has no global state: each Renderer has
// its own styles and caches. docs/design/markdown.md has the design.
package markdown

import (
	"slices"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// Style draws text; lipgloss styles are Styles.
type Style interface {
	Render(strs ...string) string
}

// Styles are what a Renderer draws with.
type Styles struct {
	Bold, Italic, Strike Style
	// Code is `code`, and code blocks that are not highlighted.
	Code Style
	// Dim draws quotes, list markers, rules, link URLs, and code labels.
	Dim Style
	// H1 and H2 draw the first two heading levels (H1 in capitals), and
	// Heading the others.
	H1, H2, Heading Style
	TableHeader     Style
	// Band draws one line of a code block or a table row on the band,
	// padded to width w.
	Band func(line string, w int) string
	// Added and Removed draw a diff block's + and - lines as Band does, on
	// the edit tool's tints; nil draws them on the band.
	Added, Removed func(line string, w int) string
	// Alerts draw a GitHub alert's title by its kind (NOTE, TIP, IMPORTANT,
	// WARNING, CAUTION); a missing kind is bold.
	Alerts map[string]Style
	// CodeStyle colors highlighted code; nil leaves all code in Code.
	CodeStyle *chroma.Style
}

// maxDocs is how many documents a Renderer keeps finished blocks for.
const maxDocs = 16

// Renderer draws Markdown with one set of Styles, keeping finished blocks
// and highlighted code. It is safe for concurrent use.
type Renderer struct {
	mu sync.Mutex
	st Styles
	// open and close are a quote's dim marks, and closeAlone the closing
	// one on a line of its own.
	open, close, closeAlone string
	parser                  parser.Parser
	// links draws web links as hyperlinks (SetLinks).
	links bool
	// docs are the documents drawn last, the most recent first.
	docs []*doc
	code codeCache
	// stats count the work done, for the tests that bound it.
	stats stats
}

type stats struct {
	// parsed is the bytes parsed and blocks the top-level blocks drawn.
	parsed, blocks int
}

// New is a Renderer that draws with st.
func New(st Styles) *Renderer {
	md := goldmark.New(goldmark.WithExtensions(extension.GFM))

	if st.Added == nil {
		st.Added = st.Band
	}
	if st.Removed == nil {
		st.Removed = st.Band
	}

	return &Renderer{st: st, open: st.Dim.Render("“ "), close: st.Dim.Render(" ”"), closeAlone: st.Dim.Render("”"), parser: md.Parser(), code: newCodeCache()}
}

// SetLinks turns web links (weblinks.go) on or off; a change drops the
// kept documents, whose lines carry the old setting.
func (r *Renderer) SetLinks(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.links != on {
		r.links, r.docs = on, nil
	}
}

// doc is a document drawn at one width with one pair of prefixes: the
// source of its finished blocks, their lines, and the last result.
type doc struct {
	width       int
	first, rest string
	// Own the growing source. A substring could otherwise pin a much
	// larger message or an earlier copy of the streaming answer.
	source    strings.Builder
	stable    int // byte offset of the unfinished block
	cost      int
	lines     []string
	out       []string
	streaming bool
	// preview holds one growing code block while this text streams.
	preview codePreview
}

// Render draws text at width w. The first line starts with first and the
// others with rest (both already styled and of equal width). A cached
// document that grows needs only the blocks after its stable prefix
// parsed again.
func (r *Renderer) Render(text string, w int, first, rest string) []string {
	return r.render(text, w, first, rest, false)
}

// RenderStreaming draws an answer in progress. Code at an open fence
// keeps its layout and gets syntax colors when the fence closes or the
// answer ends. Call Render on the final answer even if its text is the same.
func (r *Renderer) RenderStreaming(text string, w int, first, rest string) []string {
	return r.render(text, w, first, rest, true)
}

func (r *Renderer) render(text string, w int, first, rest string, streaming bool) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := r.find(text, max(w-ansi.StringWidth(rest), 10), first, rest)
	if d.out == nil || d.source.String() != text || d.streaming != streaming {
		d.streaming = streaming
		d.preview.used = false
		out := r.update(d, text)
		if len(out) < len(d.out) {
			clear(d.out[len(out):]) // release any old rows outside the shorter layout
		}
		d.out = out
		if !d.preview.used {
			d.preview = codePreview{} // the fence closed or the answer ended
		}
		if len(text) > maxDocumentBytes {
			return d.out
		}
		d.source.WriteString(text[d.source.Len():])
		d.cost = d.layoutCost()
	}
	out := slices.Clone(d.out)
	r.keep(d)

	return out
}

// find takes the document continued by text out of the cache. If only
// the finished blocks match, fork their layout so two growing answers
// can share a prefix without overwriting each other.
func (r *Renderer) find(text string, w int, first, rest string) *doc {
	best := -1
	for i, d := range r.docs {
		if d.width == w && d.first == first && d.rest == rest && strings.HasPrefix(text, d.source.String()[:d.stable]) &&
			(best < 0 || d.stable > r.docs[best].stable) {
			best = i
		}
	}
	if best < 0 {
		return &doc{width: w, first: strings.Clone(first), rest: strings.Clone(rest)}
	}
	d := r.docs[best]
	if strings.HasPrefix(text, d.source.String()) {
		r.docs = slices.Delete(r.docs, best, best+1)

		return d
	}

	// Fork the line slice too. A clipped slice can retain rows appended
	// by the other document long after that document was evicted.
	return &doc{width: w, first: d.first, rest: d.rest, stable: d.stable, lines: slices.Clone(d.lines)}
}

// update draws text for d: it parses the text after d's finished blocks,
// keeps every top-level block but the last as finished, and draws the last.
func (r *Renderer) update(d *doc, text string) []string {
	src := []byte(text[d.stable:])
	blocks, refs := r.parse(src)
	if refs {
		// A link reference definition changes links in other blocks, as
		// in Codex: draw the whole text and keep no stable prefix.
		d.stable, d.lines = 0, nil
		src = []byte(text)
		blocks, _ = r.parse(src)

		return orFirst(r.join(d, d.out[:0], src, blocks), d.first)
	}
	if n := len(blocks); n > 1 {
		if start := lineStart(src, blocks[n-1].Pos()); start > 0 {
			d.lines = r.join(d, d.lines, src, blocks[:n-1])
			d.stable += start
			blocks = blocks[n-1:]
		}
	}

	// out reuses d.out's array. row reads d.out[at] before append writes
	// index at, so it still compares each row with the previous layout.
	// render clones the result, so callers never see this array.
	out := d.out[:0]
	out = append(out, d.lines...)

	return orFirst(r.join(d, out, src, blocks), d.first)
}

// orFirst is lines, or the first prefix alone for none.
func orFirst(lines []string, first string) []string {
	if len(lines) == 0 {
		return []string{first}
	}

	return lines
}

// parse returns the top-level blocks of src and whether it defines a link
// reference.
func (r *Renderer) parse(src []byte) ([]ast.Node, bool) {
	r.stats.parsed += len(src)
	pc := parser.NewContext()
	root := r.parser.Parse(text.NewReader(src), parser.WithContext(pc))
	var blocks []ast.Node
	for n := root.FirstChild(); n != nil; n = n.NextSibling() {
		blocks = append(blocks, n)
	}

	return blocks, len(pc.References()) > 0
}

// join appends blocks to out with d's prefixes and a blank line between
// blocks.
func (r *Renderer) join(d *doc, out []string, src []byte, blocks []ast.Node) []string {
	f := frame{w: d.width}
	if d.streaming {
		f.preview = &d.preview
	}
	for _, b := range blocks {
		r.stats.blocks++
		lines := r.block(src, b, f)
		if len(lines) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, d.rest)
		}
		out = slices.Grow(out, len(lines))
		for _, l := range lines {
			out = append(out, d.row(len(out), l))
		}
	}

	return out
}

// A growing block often returns the same styled lines on every delta.
// Keep the prefixed line when both the position and text still match.
func (d *doc) row(at int, line string) string {
	prefix := d.rest
	if at == 0 {
		prefix = d.first
	}
	if at < len(d.out) {
		if prior, ok := strings.CutPrefix(d.out[at], prefix); ok && prior == line {
			return d.out[at]
		}
	}

	return prefix + line
}

// lineStart is the start of the line holding pos, or -1 for no position.
func lineStart(src []byte, pos int) int {
	if pos < 0 || pos > len(src) {
		return -1
	}
	for pos > 0 && src[pos-1] != '\n' {
		pos--
	}

	return pos
}
