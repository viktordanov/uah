package render

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/session"

	"github.com/viktordanov/uah/internal/tui/state"
)

func TestColdJumpAndResizeLayOutOnlyTheWindow(t *testing.T) {
	s := longTranscript(2000)
	c := NewCache(Amber)
	s, _ = state.Reduce(s, state.ScrollBy{Lines: 1 << 30})
	frame(s, c)
	require.Equal(t, state.BannerKey, c.rows[0].Key)
	require.Less(t, len(c.entries), 100, "distant Markdown was formatted")
	require.Less(t, len(c.heights), 100)
	pos, below := c.Anchor()
	require.Positive(t, below)
	s, _ = state.Reduce(s, state.Anchored{At: pos, Scroll: below, Width: 100})
	Screen(s, c, Frame{Width: 90, Height: 40, Composer: "λ ", ComposerHeight: 1})
	require.Less(t, len(c.entries), 100)
	require.Less(t, len(c.heights), 100)
	s, _ = state.Reduce(s, state.ScrollToBottom{})
	frame(s, c)
	require.Equal(t, "done:run-2000", c.bottom.Key)
	require.Less(t, len(c.entries), 100)
	s.Find = &state.TranscriptSearch{Query: "message", Keys: []string{"msg:m920"}}
	frame(s, c)
	require.True(t, slices.ContainsFunc(c.rows, func(p state.TextPos) bool { return p.Key == "msg:m920" }))
	require.Less(t, len(c.entries), 100)
}

func TestPinnedScrollUsesExactRowsWhileEstimatesChange(t *testing.T) {
	s := longTranscript(400)
	s.NoPromptPin = true // compare every underlying row, including the first
	c := NewCache(Amber)
	s = scrolledTo(s, c, "middle")
	frame(s, c)
	for _, delta := range []int{1, 1, -1, 5, 4, -3, 1, -5} {
		before := slices.Clone(c.rows)
		s, _ = state.Reduce(s, state.ScrollBy{Lines: delta})
		frame(s, c)
		if delta > 0 {
			assert.Equal(t, before[:len(before)-delta], c.rows[delta:])
		} else {
			assert.Equal(t, before[-delta:], c.rows[:len(before)+delta])
		}
		pos, below := c.Anchor()
		s, _ = state.Reduce(s, state.Anchored{At: pos, Scroll: below, Width: 100})
	}
	before := slices.Clone(c.rows)
	s, _ = state.Reduce(s, core.RunStarted{RunID: "live", At: s.Now})
	s, _ = state.Reduce(s, core.UserMessage{ID: "fresh", Text: "live input", At: s.Now})
	frame(s, c)
	// The live status takes two rows above the composer. The bottom row
	// and all rows that still fit must retain their text positions.
	require.LessOrEqual(t, len(c.rows), len(before))
	assert.Equal(t, before[len(before)-len(c.rows):], c.rows)
	pos, below := c.Anchor()
	s, _ = state.Reduce(s, state.Anchored{At: pos, Scroll: below, Width: 100})
	assert.True(t, s.NewBelow)
}

func TestLayoutLRUEvictsStyledLinesByBytes(t *testing.T) {
	c := NewCache(Amber)
	c.heights = map[string]itemHeight{"0": {version: 1, rows: 100}}
	block := strings.Repeat("x", maxLayoutBytes/8)
	for i := range 7 {
		c.keep(fmt.Sprint(i), cacheEntry{lines: []string{block}})
	}
	c.order.MoveToFront(c.entries["0"].elem)
	c.keep("7", cacheEntry{lines: []string{block}})
	assert.LessOrEqual(t, c.layoutBytes, maxLayoutBytes)
	assert.Contains(t, c.entries, "0")
	assert.NotContains(t, c.entries, "1")
	c.keep("0", cacheEntry{lines: []string{block, block, block, block, block, block, block, block}})
	assert.NotContains(t, c.entries, "0", "an oversized entry is not retained")
	assert.Equal(t, 100, c.heights["0"].rows, "heights outlive styles")
	assert.Len(t, c.entries, c.order.Len())
}

// Older pages belong above the loaded window. Neither the banner nor
// prepending a page should pull the drag off the message being copied.
func TestPendingPageKeepsAnchorAndSelectionAcrossReflow(t *testing.T) {
	s := longTranscript(100)
	s.OlderRuns = 2
	c := NewCache(Amber)
	s = scrolledTo(s, c, "top")
	f := Frame{Width: 100, Height: 40, Composer: "λ ", ComposerHeight: 1}
	Screen(s, c, f)
	require.Equal(t, "msg:m1", c.rows[0].Key, "the banner belongs before the oldest page")
	before := slices.Clone(c.rows)
	pos, below := c.Anchor()
	s, _ = state.Reduce(s, state.Anchored{At: pos, Scroll: below, Width: f.Width})
	s, _ = state.Reduce(s, state.MousePress{At: state.TextPos{Key: "msg:m1", Line: 2, Col: 2}, When: s.Now})
	s, _ = state.Reduce(s, state.MouseDrag{At: state.TextPos{Key: "msg:m1", Line: 2, Col: 8}})
	text, _ := SelectedText(s, c, f)
	require.Equal(t, "message", text)
	prefix := session.LoadedRun{
		Record: harness.RunRecord{Complete: true, Result: core.Result{Request: core.Request{RunID: "prior-run", SessionID: s.SessionID}, Status: core.StatusOK, StartedAt: s.Now}},
		Events: []core.Event{core.UserMessage{ID: "prior", Text: "from the previous page"}, core.AssistantMessage{Text: "older answer", Final: true}},
	}
	s, _ = state.Reduce(s, state.HistoryPrepended{Runs: []session.LoadedRun{prefix}, Remaining: 1})
	Screen(s, c, f)
	assert.Equal(t, before, c.rows)
	f.Width = 60
	Screen(s, c, f)
	assert.Equal(t, pos, c.bottom)
	text, _ = SelectedText(s, c, f)
	assert.Equal(t, "message", text)
	assert.Equal(t, -1, c.MaxScroll(), "the newly loaded page is now above the pinned row")
}

func TestPinnedTailReusesMeasuredHeightsAfterEviction(t *testing.T) {
	var s state.State
	s.Items = []state.Item{
		{Key: "pinned", Kind: state.KindNotice, Text: "pinned text"},
		{Key: "answer", Kind: state.KindAssistant, Text: strings.Repeat("a **formatted** word ", 100)},
		{Key: "last", Kind: state.KindUser, Text: "follow up"},
	}
	c := NewCache(Amber)
	c.prepareLayout(&s, 100)
	view := func() *viewport { return &viewport{s: &s, c: c, w: 100, h: 1, drawn: make(map[int][]string)} }
	// A cached estimate for a long answer cannot serve as its exact height.
	_ = view().height(1)
	p := rowPoint{item: 0}
	rows := view().below(p)
	require.Contains(t, c.entries, "answer")
	c.forget("answer", c.entries["answer"])
	assert.Equal(t, rows, view().below(p))
	assert.NotContains(t, c.entries, "answer", "counting an evicted tail must not redraw it")
	// New text and changes to adjacent spacing still require exact rows.
	s.Items[0].Kind = state.KindUser
	s.Items[0].Version++
	p.line = len(view().lines(0)) - 1
	assert.Equal(t, rows+1, view().below(p))
	s.Items[1].Version++
	s.Items[1].Text = "short"
	assert.Less(t, view().below(p), rows)
	require.Contains(t, c.entries, "answer")
}
