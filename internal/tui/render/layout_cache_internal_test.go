package render

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/tui/state"
)

func TestLayoutBudgetAcrossAgentView(t *testing.T) {
	c := NewCache(Amber)
	s := longTranscript(10)
	frame(s, c)
	fill := func(cache *Cache) {
		for i := range 6 {
			cache.keep(fmt.Sprint(i), cacheEntry{lines: []string{strings.Repeat("x", 1<<20)}})
		}
	}
	fill(c)
	s, _ = state.Reduce(s, state.AgentViewOpened{ID: "child", Nickname: "Ada", Events: []core.Event{core.AssistantMessage{Text: "child response", Final: true}}})
	frame(s, c)
	require.NotNil(t, c.view)
	fill(c.view)
	t.Logf("%d bytes of entries and %d bytes of Markdown for both transcripts", c.layoutBytes+c.view.layoutBytes, c.styles.markdown.CachedBytes())
	assert.Same(t, c.styles.markdown, c.view.styles.markdown)
	assert.LessOrEqual(t, c.layoutBytes+c.view.layoutBytes+c.styles.markdown.CachedBytes(), maxLayoutBytes)
	s, _ = state.Reduce(s, state.CloseAgentView{})
	frame(s, c)
	assert.True(t, c.view == nil, "closing a view must release its retained layouts")
}

func TestPinnedLinkResolutionIsNotOutput(t *testing.T) {
	s := longTranscript(100)
	s.FileLinks = state.LinksPeek
	s.Settings.Workspace = "/w"
	// A reference definition occupies many estimated lines and no rendered rows.
	text := "Read here.go.\n\n[unused]: https://example.org/" + strings.Repeat("x", 3000)
	s, _ = state.Reduce(s, core.AssistantMessage{Text: text, Final: true})
	i := len(s.Items) - 1
	key := s.Items[i].Key
	for n := range 100 {
		s, _ = state.Reduce(s, core.UserMessage{ID: fmt.Sprintf("later-%d", n), Text: "later"})
	}
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	c.spacedLines(&s, i, 100)
	require.True(t, c.heights[key].measured)
	report := func() {
		frame(s, c)
		s, _ = state.Reduce(s, c.AnchorReport(100, 0))
	}
	report()
	s.NewBelow = false
	pin, before := s.Anchor, s.Scroll
	resolved := state.ResolvedLinks{Key: key, Text: text, Links: map[string]state.FileLink{"here.go": {Path: "/w/here.go"}}}
	s, _ = state.Reduce(s, state.LinksResolved{Generation: s.TranscriptGen, Messages: []state.ResolvedLinks{resolved}})
	report()
	assert.Equal(t, pin, s.Anchor)
	assert.Equal(t, before, s.Scroll, "OSC 8 changes no text geometry")
	assert.False(t, s.NewBelow, "asynchronous link resolution is not new output")
	assert.Contains(t, strings.Join(c.transcriptLines(&s, i, 100), "\n"), "file:///w/here.go")
	report()
	assert.False(t, s.NewBelow)
	s, _ = state.Reduce(s, core.AssistantMessage{Text: "received", Final: true})
	report()
	assert.True(t, s.NewBelow, "a real answer still signals new activity")
}

func TestPinnedImageRedrawIsNotOutput(t *testing.T) {
	s := longTranscript(24)
	s, _ = state.Reduce(s, state.GraphicsReported{CellWidth: 10, CellHeight: 20, Base: 77})
	s, _ = state.Reduce(s, core.UserMessage{ID: "pin", Text: "stay here"})
	ref := strings.Repeat("a", 64) + ".png"
	raw := images.Join("look at [Image #1]", []images.Image{{Label: "[Image #1]", Ref: ref, Width: 300, Height: 200}})
	s, _ = state.Reduce(s, core.UserMessage{ID: "photo", Text: raw})
	c := NewCache(Amber)
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1})
	s, _ = state.Reduce(s, state.Anchored{At: state.TextPos{Key: "msg:pin", Line: 1}, Scroll: 1, Width: 100})
	report := func() {
		frame(s, c)
		s, _ = state.Reduce(s, c.AnchorReport(100, 0))
	}
	report()
	s.NewBelow = false
	before, pin := s.Scroll, s.Anchor
	s, _ = state.Reduce(s, state.ImageShown{Ref: ref, ID: 77, Cols: 3, Rows: 2})
	report()
	require.Equal(t, pin, s.Anchor)
	require.Greater(t, s.Scroll, before, "showing an image changes its height")
	assert.False(t, s.NewBelow, "the terminal acknowledged an existing image")
	s, _ = state.Reduce(s, core.AssistantMessage{Text: "received", Final: true})
	report()
	assert.True(t, s.NewBelow)
}

func TestLayoutBudgetIncludesMarkdown(t *testing.T) {
	c := NewCache(Amber)
	c.keep("prior", cacheEntry{lines: []string{strings.Repeat("x", maxLayoutBytes-4096)}})
	prior := c.layoutBytes
	it := state.Item{Kind: state.KindAssistant, Key: "new", Text: strings.Repeat("y", 1800), Final: true}
	c.lines(&it, 100, time.Time{}, view{})
	entry, ok := c.entries[it.Key]
	require.True(t, ok)
	require.Less(t, prior+entry.cost, maxLayoutBytes, "the item alone would fit")
	md := c.styles.markdown.CachedBytes()
	require.Greater(t, prior+entry.cost+md, maxLayoutBytes, "the extra Markdown layout forces eviction")
	_, retained := c.entries["prior"]
	assert.False(t, retained)
	assert.LessOrEqual(t, c.layoutBytes+md, maxLayoutBytes)
}

func TestLayoutBudgetReconcilesLiveRows(t *testing.T) {
	s, _ := state.Reduce(state.New(time.Time{}), state.AgentViewOpened{ID: "viewer", Nickname: "Ada"})
	c := NewCache(Amber)
	frame(s, c)
	require.NotNil(t, c.view)
	block := strings.Repeat("x", maxLayoutBytes/2-512)
	c.keep("prior", cacheEntry{lines: []string{block}})
	c.view.keep("active", cacheEntry{lines: []string{block}})
	require.Positive(t, c.layoutBytes)
	require.Positive(t, c.view.layoutBytes)
	// Simulate growth of the shared renderer outside normal item
	// insertion. A live row bypasses the styled-line LRU entirely.
	c.styles.markdown.Render(strings.Repeat("y", 2000), 100, "", "")
	total := func() int { return c.layoutBytes + c.view.layoutBytes + c.styles.markdown.CachedBytes() }
	require.Greater(t, total(), maxLayoutBytes)
	live := state.Item{Kind: state.KindTool, Tool: state.ToolRunning, Name: "Bash", Key: "live"}
	c.view.lines(&live, 100, s.Now, view{})
	assert.LessOrEqual(t, total(), maxLayoutBytes)
	assert.Zero(t, c.layoutBytes, "the inactive transcript yields space first")
	assert.Positive(t, c.view.layoutBytes)
}
