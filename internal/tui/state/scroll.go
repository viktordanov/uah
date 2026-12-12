package state

// Scrolling back while output streams in, as Codex's transcript does: the
// window scrolled up stays on the text it shows, however much arrives
// below it or changes above it, and a pill over its last row says new
// output came ("New activity · ↓ Back to bottom") until it follows the
// bottom again. The renderer finds Anchor, the line on the window's bottom
// row, and draws the window from it; the shell reports the window it drew
// (Anchored), so Scroll tracks the distance below it. A drag that selects
// text pins the window too, so the text under the mouse holds still.

// TailVersion identifies changes to the items at and below an anchor
// independently of the row estimates stored by the renderer.
type TailVersion struct{ Items, Versions, Output int }

// Anchored reports the window the last frame drew while pinned: At is the
// transcript line on its bottom row, Scroll the estimated rows below it, and Width
// the window's width.
type Anchored struct {
	At     TextPos
	Tail   TailVersion
	Scroll int
	Width  int
	// PastTop counts rows the frame could not walk before the first
	// loaded row. Only the part requested by a scroll can carry over.
	PastTop, Height int
}

// ContinueScroll consumes queued movement after a page arrives. Limit
// each step to a terminal height so even a one-row viewport walks exact
// lines and the shell can accept new input between steps.
type ContinueScroll struct{}

func (s *State) continueScroll() {
	if s.Backtrack != nil || s.Find != nil || s.ViewShown() || s.Mode != ModeChat {
		s.PendingScroll = 0

		return
	}
	if step := min(s.PendingScroll, max(1, s.anchorLayout.height)); step > 0 {
		s.PendingScroll -= step
		s.scrollBy(step)
	}
}

// layout is what a window's lines depend on besides the items: a resize,
// ctrl+t, or /reasoning draws the same items in more or fewer lines.
type layout struct {
	width, height      int
	details, reasoning bool
}

// Pinned reports whether the window holds its text in place while
// scrolled up, waiting for older rows or selecting text with a drag.
// A downward step can exhaust an estimated Scroll before the real end.
// Keep its starting row until the renderer reports where it landed.
func (s State) Pinned() bool {
	return s.Scroll > 0 || s.PendingScroll > 0 || s.moveFrom.Key != "" || (s.Selection != nil && s.Selection.Dragging && s.Selection.moved)
}

// anchored takes the window the shell drew. More lines below the same
// anchor are new output only if the underlying items changed. Without
// estimates, the exact row count alone still suffices.
func (s *State) anchored(e Anchored) {
	if !s.Pinned() {
		return
	}
	l := layout{width: e.Width, height: e.Height, details: s.Details, reasoning: s.ShowReasoning}
	changed := e.Tail.Items == 0 || e.Tail != s.anchorTail
	// New text and patch results can arrive without changing the
	// estimated height, or while another row shrinks.
	grew := e.Scroll > s.Scroll || (s.anchorTail.Items > 0 && e.Tail.Output > s.anchorTail.Output)
	s.anchorTail = e.Tail
	if changed && s.Anchor.Key != "" && e.At == s.Anchor && l == s.anchorLayout && grew {
		s.NewBelow = true
	}
	if s.moveLines > 0 && e.PastTop > 0 {
		// A short transcript can also leave empty rows above its first
		// item. Carry only the requested movement, including earlier
		// steps queued while this page was being read.
		if s.OlderRuns > 0 {
			s.PendingScroll += min(s.moveLines, e.PastTop)
		} else {
			s.PendingScroll = 0
		}
	}
	s.Anchor, s.Scroll, s.anchorLayout = e.At, e.Scroll, l
	s.moveFrom, s.moveLines = TextPos{}, 0
}

// toBottom cancels movement even if the last page already fit in the
// window or a drag still pins the transcript. A late read can add history
// but cannot scroll away from a newly sent message.
func (s *State) toBottom() {
	s.Scroll, s.PendingScroll, s.NewBelow = 0, 0, false
	s.Anchor, s.moveFrom, s.moveLines = TextPos{}, TextPos{}, 0
}

// follow drops the anchor and the new-output pill once the window follows
// the bottom again.
func (s *State) follow() {
	if !s.Pinned() {
		s.Anchor, s.NewBelow = TextPos{}, false
		s.moveFrom, s.moveLines = TextPos{}, 0
	}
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

func (s *State) scrollBy(n int) {
	if s.Anchor.Key != "" {
		s.moveFrom, s.moveLines = s.Anchor, 0
	}
	if n < 0 {
		s.PendingScroll = 0
	}
	s.moveLines += n
	s.Scroll, s.Anchor = max(0, s.Scroll+n), TextPos{}
}
