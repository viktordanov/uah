package state

// Scrolling back while output streams in, as Codex's transcript does: the
// window scrolled up stays on the text it shows, however much arrives
// below it or changes above it, and a pill over its last row says new
// output came ("New activity · ↓ Back to bottom") until it follows the
// bottom again. The renderer finds Anchor, the line on the window's bottom
// row, and draws the window from it; the shell reports the window it drew
// (Anchored), so Scroll tracks the distance below it. A drag that selects
// text pins the window too, so the text under the mouse holds still.

// TailVersion counts visible items including the anchor, revisions of
// mutable text, and output and completions below it. An empty value
// denotes a report without activity counters.
type TailVersion struct {
	Items, Versions, Output, Completions int
	// The anchor's own remaining rows are exact. A status change on
	// that item must not turn a height change elsewhere into activity.
	AnchorRows, AnchorVersion int
}

// Anchored reports the window the last frame drew while pinned: At is the
// transcript line on its bottom row, Scroll the estimated rows below it, and Width
// the window's width.
type Anchored struct {
	At     TextPos
	First  string
	Tail   TailVersion
	Scroll int
	Width  int
	// PastTop counts rows the frame could not walk before the first
	// loaded row. Only the part requested by a scroll can carry over.
	PastTop, PastBottom, Height int
	ColdTop                     bool
	// LeftTopEdge stops a drag's deferred upward steps as soon as the
	// held pointer leaves the top, even before another tick or release.
	LeftTopEdge bool
}

// CanScrollTranscript reports whether manual scrolling controls the
// visible transcript. Search and rewind position their own windows,
// even while waiting for a match or a page. An agent shown in place
// of the main transcript has its own independent scroll position.
func (s State) CanScrollTranscript() bool {
	return s.Mode == ModeChat && s.Peek == nil && (s.ViewShown() || (s.Find == nil && s.Backtrack == nil))
}

// ContinueScroll consumes queued movement after a page arrives. Limit
// each step to a terminal height so even a one-row viewport walks exact
// lines and the shell can accept new input between steps.
type ContinueScroll struct{}

func (s *State) continueScroll() {
	if s.PendingScroll < 0 {
		step := max(s.PendingScroll, -max(1, s.anchorLayout.height))
		left := s.PendingScroll - step
		s.scrollBy(step, 0)
		s.PendingScroll = left

		return
	}
	if step := min(s.PendingScroll, max(1, s.anchorLayout.height)); step > 0 {
		// Spend explicit input first. The edge timer's contribution
		// remains cancellable even when this step spans another page.
		edge := max(0, step-(s.PendingScroll-s.pendingEdge))
		s.PendingScroll -= step
		s.pendingEdge -= edge
		s.scrollBy(step, edge)
	}
}

// layout is what a window's lines depend on besides the items: a resize,
// ctrl+t, or /reasoning draws the same items in more or fewer lines.
type layout struct {
	width, height                         int
	details, reasoning, noGroups, noFolds bool
}

// Pinned reports whether the window holds its text in place while
// scrolled up, waiting for older rows or selecting text with a drag.
// A downward step can exhaust an estimated Scroll before the real end.
// Keep its starting row until the renderer reports where it landed.
func (s State) Pinned() bool {
	return s.Scroll > 0 || s.PendingScroll != 0 || s.moveFrom.Key != "" || (s.Selection != nil && s.Selection.Dragging && s.Selection.moved)
}

// anchored takes the window the shell drew. More lines below the same
// anchor are new output only if the underlying items changed. A redraw
// or a better estimate can change the distance without new activity.
func (s *State) anchored(e Anchored) {
	if !s.Pinned() {
		return
	}
	l := layout{width: e.Width, height: e.Height, details: s.Details, reasoning: s.ShowReasoning, noGroups: s.NoToolGroups, noFolds: s.NoRunFolds}
	if s.Anchor.Key != "" && l == s.anchorLayout && s.newOutput(e) {
		s.NewBelow = true
	}
	s.anchorTail = e.Tail
	s.historyTop = e.First
	if s.moveLines < 0 && e.PastBottom > 0 {
		s.PendingScroll -= min(-s.moveLines, e.PastBottom)
	}
	if s.moveLines > 0 && e.PastTop > 0 {
		// A short transcript can also leave empty rows above its first
		// item. Carry only the requested movement, including earlier
		// steps queued while this page was being read.
		if s.OlderRuns > 0 || e.ColdTop {
			missed := min(s.moveLines, e.PastTop)
			s.PendingScroll += missed
			s.pendingEdge += min(s.moveEdge, missed)
		} else {
			s.clearPendingScroll()
		}
	}
	if e.LeftTopEdge {
		s.stopEdgeScroll()
	}
	s.Anchor, s.Scroll, s.anchorLayout = e.At, e.Scroll, l
	s.moveFrom, s.moveLines, s.moveEdge, s.moveReveal = TextPos{}, 0, 0, ""
}

// newOutput compares like-for-like counts. A live row switching to an
// estimate can shrink the distance even as a visible item arrives. A
// run ending can also discard a much larger unfinished answer.
func (s *State) newOutput(e Anchored) bool {
	before, now := s.anchorTail, e.Tail
	if before.Items == 0 || now.Items == 0 {
		return e.At == s.Anchor && e.Scroll > s.Scroll
	}
	if e.At == s.Anchor {
		return now.Items > before.Items || now.Output > before.Output || now.Completions > before.Completions ||
			(now.Versions > before.Versions && e.Scroll > s.Scroll) ||
			(now.AnchorVersion > before.AnchorVersion && now.AnchorRows > before.AnchorRows)
	}
	if e.PastTop == 0 {
		return false
	}
	// At the top, a disappearing progress panel can uncover extra
	// rows. Compare completions below the previous bottom row, adding
	// back only those crossed by the expansion of this window.
	from, to := s.Order(s.Anchor.Key), s.Order(e.At.Key)
	if from < -1 || to < from || (from == to && e.At.Line <= s.Anchor.Line) {
		return false
	}
	for i := from + 1; i <= to; i++ {
		if s.Items[i].ShowsCompletion(s.Details) {
			now.Completions++
		}
	}

	return now.Completions > before.Completions
}

func (s *State) clearPendingScroll() {
	s.PendingScroll, s.pendingEdge = 0, 0
	s.RefillAfterRewind = false
}

// A selection can finish while unrelated wheel or key steps are still
// waiting for a page. Only the edge timer stops with the drag.
func (s *State) stopEdgeScroll() {
	s.PendingScroll -= s.pendingEdge
	s.pendingEdge = 0
}

// toBottom cancels movement even if the last page already fit in the
// window or a drag still pins the transcript. A late read can add history
// but cannot scroll away from a newly sent message.
func (s *State) toBottom() {
	s.dismissHistoryFailure()
	s.clearPendingScroll()
	s.Scroll, s.NewBelow = 0, false
	s.Anchor, s.moveFrom, s.moveLines, s.moveEdge, s.moveReveal = TextPos{}, TextPos{}, 0, 0, ""
}

// follow drops the anchor and the new-output pill once the window follows
// the bottom again.
func (s *State) follow() {
	// A release delivered to a different view never reaches the drag.
	if sel := s.Selection; sel != nil && sel.Dragging && !s.CanSelectTranscript() {
		s.Selection = nil
		s.stopEdgeScroll()
	}
	// Cancel unspent rows when another view takes over. Waiting until
	// the read finishes would let a quick open and cancel move the
	// original window, depending on when the page arrived.
	if s.PendingScroll != 0 && (s.ViewShown() || !s.CanScrollTranscript()) {
		s.clearPendingScroll()
	}
	if !s.Pinned() {
		s.historyTop = ""
		s.Anchor, s.NewBelow = TextPos{}, false
		s.moveFrom, s.moveLines, s.moveEdge, s.moveReveal = TextPos{}, 0, 0, ""
	}
}

// Reveal is the item whose end an opened group's pending move brings into
// view: the window scrolls down to it, but not past its header at the top.
func (s State) Reveal() string {
	if s.Anchor.Key != "" {
		return ""
	}

	return s.moveReveal
}

// ScrollStart is the last pinned row and the number of rows to move up
// from it. Distant items may have only estimated heights. Moving from the
// last frame keeps a wheel step exactly one row even then.
func (s State) ScrollStart() (TextPos, int) {
	if s.Anchor.Key != "" {
		return s.Anchor, 0
	}

	return s.moveFrom, s.moveLines
}

func (s *State) scrollBy(n, edge int) {
	if n > 0 && s.PendingScroll < 0 {
		s.clearPendingScroll()
	}
	s.moveReveal = ""
	if s.Anchor.Key != "" {
		s.moveFrom, s.moveLines, s.moveEdge = s.Anchor, 0, 0
	}
	if edge < 0 {
		// Reversing a held drag cancels its own upward movement.
		s.stopEdgeScroll()
	} else if n < 0 && s.PendingScroll >= 0 {
		s.clearPendingScroll()
	}
	s.moveLines += n
	s.moveEdge = min(max(s.moveLines, 0), s.moveEdge+max(0, edge))
	s.Scroll, s.Anchor = max(0, s.Scroll+n), TextPos{}
}
