package markdown

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A short answer can produce megabytes of styled output. Exercise real
// padded code blocks rather than allocating a huge Markdown source.
func TestRendererRetainedLayouts(t *testing.T) {
	r := New(testStyles())
	for i := range maxDocs {
		src := fmt.Sprintf("answer %d\n\n~~~\nvalue\n~~~\n\nend", i)
		got := r.Render(src, 256<<10, "", "")
		require.Len(t, got, 5)
		require.Contains(t, got[2], "value")
	}
	payload := 0
	for _, d := range r.docs {
		for _, line := range d.out {
			payload += len(line)
		}
	}
	t.Logf("%d bytes in %d cached documents' output alone", payload, len(r.docs))
	require.NotZero(t, payload, "keep reusable layouts that fit")
	assert.LessOrEqual(t, payload, r.CachedBytes())
	assert.LessOrEqual(t, r.CachedBytes(), 2<<20)
	r.SetLinks(true)
	assert.Empty(t, r.docs)
	assert.Equal(t, r.code.bytes, r.CachedBytes(), "changing links drops only document storage")
}

func TestRendererOversizedLines(t *testing.T) {
	for _, mode := range []string{"finished", "streaming"} {
		t.Run(mode, func(t *testing.T) {
			r := New(testStyles())
			src := "~~~\nvalue\n"
			render := r.Render
			if mode == "streaming" {
				render = r.RenderStreaming
			} else {
				src += "~~~"
			}
			out := render(src, 3<<20, "", "")
			require.Len(t, out, 1)
			require.Greater(t, len(out[0]), 8<<20)
			assert.Zero(t, len(r.docs), "the rendering and any open-fence preview are frame-local")
		})
	}
}

func TestRendererRetainedCode(t *testing.T) {
	r := New(testStyles())
	for i := range 32 {
		code := fmt.Sprint(i) + strings.Repeat("x", 160<<10)
		require.Len(t, r.highlight("", code), 1)
	}
	size := 0
	for key, lines := range r.code.lines {
		size += len(key.code)
		for _, line := range lines {
			size += len(line)
		}
	}
	t.Logf("%d bytes in %d cached code blocks", size, len(r.code.lines))
	require.NotZero(t, size)
	assert.LessOrEqual(t, size, r.CachedBytes())
	assert.LessOrEqual(t, r.CachedBytes(), maxHighlightBytes)
	before := r.CachedBytes()
	r.highlight("", strings.Repeat("a", maxHighlightBytes))
	assert.Equal(t, before, r.CachedBytes(), "oversized code must not displace a useful entry")
	r.highlight(strings.Repeat("z", 1024), "example")
	for lang := range r.code.lexers {
		assert.LessOrEqual(t, len(lang), 256, "an oversized language must not become a retained lexer key")
	}
}

func TestRendererForkOwnsStableRows(t *testing.T) {
	r := New(testStyles())
	first, second := "common\n\none", "common\n\ntwo"
	out := r.Render(first, 80, "", "")
	out[0] = "changed"
	r.Render(second, 80, "", "")
	require.Len(t, r.docs, 2)
	a, b := r.docs[0], r.docs[1]
	require.NotEmpty(t, a.lines)
	require.NotEmpty(t, b.lines)
	assert.NotSame(t, &a.lines[0], &b.lines[0], "forked slices cannot keep each other's later appends alive")
	assert.Equal(t, second, a.source.String())
	assert.Equal(t, first, b.source.String())
	assert.Equal(t, "common", b.out[0], "callers may restyle their copy")
}

func TestRendererReleasesEvictedRows(t *testing.T) {
	r := New(testStyles())
	for i := range maxDocs {
		r.Render("~~~\nline\n~~~", 8192+i, "", "")
	}
	require.Len(t, r.docs, maxDocs)
	r.Render("~~~\nline\n~~~", 500000, "", "")
	require.Less(t, len(r.docs), maxDocs)
	for _, d := range r.docs[len(r.docs):cap(r.docs)] {
		require.True(t, d == nil, "the backing array must not keep an evicted layout")
	}
}

func TestRendererGrowingPreviewCrossesLimit(t *testing.T) {
	r := New(testStyles())
	src := "~~~\nline\n"
	r.RenderStreaming(src, 4096, "", "")
	require.Len(t, r.docs, 1)
	require.NotEmpty(t, r.docs[0].preview.rows)
	src += strings.Repeat("line\n", 128)
	out := r.RenderStreaming(src, 4096, "", "")
	require.Len(t, out, 129)
	assert.Zero(t, r.CachedBytes(), "the growing answer and its preview no longer fit")
	want := New(testStyles()).Render(src, 4096, "", "")
	assert.True(t, slices.Equal(want, r.Render(src, 4096, "", "")), "finishing after eviction still renders all rows")
}

func TestRendererLargePreviewReusesCompleteRows(t *testing.T) {
	st := testStyles()
	band, draws := st.Band, 0
	st.Band = func(line string, width int) string {
		draws++
		return band(line, width)
	}
	r := New(st)
	src := "intro\n\n~~~\n" + strings.Repeat("line\n", 80)
	out := r.RenderStreaming(src, 4096, "● ", "  ")
	require.Equal(t, 80, draws)
	require.Greater(t, 2*rowsCost(out), maxDocumentBytes, "the prefixed result and preview cannot both stay cached")
	out[0] = "changed"
	out = r.RenderStreaming(src+"more\n", 4096, "● ", "  ")
	assert.Equal(t, 81, draws, "only the new code line needs wrapping and tinting")
	assert.Contains(t, out[0], "intro")
	assert.Contains(t, out[len(out)-1], "more")
	assert.LessOrEqual(t, r.CachedBytes(), maxDocumentBytes)
}
