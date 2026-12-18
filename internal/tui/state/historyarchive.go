package state

import (
	"fmt"
	"slices"
)

// HistoryResize reports the terminal row count even when the tail isn't
// pinned and there will be no Anchored report.
type HistoryResize int

// The first loaded page and anything appended to it stay at the live
// end. Earlier pages are numbered 1, 2, ... going backwards in time.
// A resident page occupies n consecutive items, a cold page just one
// marker. References share the immutable directory and compaction index.
type historyArchive struct {
	pages  []historySpan
	cold   map[string]int   // markers and searchable keys in absent pages
	seen   map[string]int   // other external IDs until the oldest page arrives
	agents map[string]*Item // subagent views remain addressable while their page is absent
	next   *HistorySource
	rewind string // target while awaiting the session's acknowledgement
}

type historySpan struct {
	source *HistorySource
	marker string
	n      int
	cold   bool
	pin    bool
	users  []string
	open   []string
	query  string
	hits   []string
}

func (s *State) archivePage(e HistoryPrepended, added int) {
	source := e.source
	source.page = len(s.archive.pages) + 1
	span := historySpan{
		source: source, marker: fmt.Sprintf("history:%d", e.Remaining),
		n: added, query: e.query, hits: e.matches,
	}
	if source.skip != nil {
		span.hits = slices.DeleteFunc(span.hits, func(key string) bool { return source.skip[key] })
	}
	for i := range added {
		it := &s.Items[i]
		if it.Kind == KindShell && it.Live() {
			span.pin = true
		}
		if it.Kind == KindUser && it.Input == InputDelivered {
			span.users = append(span.users, it.Key)
		}
	}
	s.archive.pages = append(s.archive.pages, span)
}

// span is the page whose cold marker or absent row has key, or nil.
// Page numbers start at 1, so a missing key maps to no page.
func (a *historyArchive) span(key string) *historySpan {
	if page := a.cold[key]; page > 0 {
		return &a.pages[page-1]
	}

	return nil
}

// pageOf returns zero for the live tail.
func (s *State) pageOf(key string) int {
	if page := s.archive.cold[key]; page != 0 {
		return page
	}
	if key == BannerKey {
		return len(s.archive.pages)
	}
	i, ok := s.index.at(key)
	if !ok {
		return 0
	}
	offset := s.ItemOffset(i)
	if offset >= 0 {
		return 0
	}
	for j, p := range s.archive.pages {
		offset += p.n
		if offset >= 0 {
			return j + 1
		}
	}

	return 0
}

// HistoryNeeded is the next already visited page wanted by a scroll,
// search or rewind. It never advances the cursor into unseen history.
func (s *State) HistoryNeeded() *HistorySource { return s.archive.next }

// HasColdHistory reports whether a local scroll can meet a gap in
// already visited rows. A cold marker is never a selectable row.
func (s *State) HasColdHistory() bool { return len(s.archive.cold) != 0 }

// A search or rewind can temporarily take over a scrolled window.
// Keep the original anchor and the selection even when the new focus
// is far away, without loading every page between them.
type historyWindow struct {
	current, first, last     int
	bottom, top              int
	selectedFrom, selectedTo int
	rewind                   int
}

func (w historyWindow) pinned(n int) bool {
	return n == w.rewind || (n >= w.bottom && n <= w.top) ||
		(n >= w.selectedFrom && n <= w.selectedTo)
}

func (s *State) historyWindow() historyWindow {
	at, _ := s.ScrollStart()
	w := historyWindow{bottom: s.pageOf(at.Key), top: s.pageOf(s.historyTop), rewind: s.pageOf(s.archive.rewind)}
	if sel := s.Selection; sel != nil {
		a, b := s.pageOf(sel.Anchor.Key), s.pageOf(sel.Head.Key)
		w.selectedFrom, w.selectedTo = min(a, b), max(a, b)
	}
	key := s.Find.Key()
	if s.Backtrack != nil {
		key = s.Backtrack.Key
	}
	w.current = w.bottom
	if key != "" {
		w.current = s.pageOf(key)
	}
	w.first, w.last = w.current-1, w.current+1
	switch {
	case key != "":
		if i := s.Order(key); i >= 0 {
			w.first = min(w.first, s.pageEdge(i, 1))
			w.last = max(w.last, s.pageEdge(i, -1))
		}
	case s.Pinned():
		w.last = max(w.last, w.top+1)
	default:
		w.last = max(w.last, s.pageEdge(len(s.Items)-1, -1))
	}

	return w
}

// Search, rewind and the unpinned tail have no bottom-row report. One
// visible item occupies at least one row. On tall screens conservatively
// keep enough pages to cover the window, stopping at the first gap.
func (s *State) pageEdge(i, dir int) int {
	for left := s.historyHeight; i >= 0 && i < len(s.Items); i += dir {
		it := &s.Items[i]
		if s.TranscriptVisible(it) {
			left--
		}
		if left <= 0 || it.Kind == KindHistoryPage {
			return s.pageOf(it.Key)
		}
	}
	if dir < 0 {
		return len(s.archive.pages)
	}

	return 0
}

func (s *State) fitHistory() {
	a := &s.archive
	a.next = nil
	// A short history already fits the working set of the live tail,
	// one visible page and neighbors. Avoid churn near this boundary.
	if len(a.pages) <= 4 && len(a.cold) == 0 {
		return
	}
	searching := s.Find != nil && s.Find.Searching
	if searching && s.OlderRuns == 0 {
		// The snapshot has handed the worker the current page boundaries.
		return
	}
	w := s.historyWindow()
	// Read the target itself before any adjacent page.
	if w.current > 0 && a.pages[w.current-1].cold {
		a.next = a.pages[w.current-1].source
	}
	offset := 0
	for i := range a.pages {
		span := &a.pages[i]
		if !searching {
			span.query, span.hits = "", nil
		}
		n := i + 1
		if n >= w.first && n <= w.last {
			if span.cold && a.next == nil {
				a.next = span.source
			}
		} else if !span.cold && !span.pin && !w.pinned(n) {
			s.evictPage(span, -s.index.first-offset-span.n)
		}
		offset += span.n
	}
}

func (s *State) evictPage(p *historySpan, start int) {
	if s.archive.cold == nil {
		s.archive.cold = make(map[string]int)
	}
	s.archive.cold[p.marker] = p.source.page
	p.open = p.open[:0]
	for i := start; i < start+p.n; i++ {
		it := &s.Items[i]
		switch it.Kind {
		case KindAgent:
			if s.archive.agents == nil {
				s.archive.agents = make(map[string]*Item)
			}
			agent := *it
			s.archive.agents[it.Key] = &agent
			s.archive.cold[it.Key] = p.source.page
		case KindUser, KindAssistant:
			s.archive.cold[it.Key] = p.source.page
		case KindTool, KindShell:
			if s.OlderRuns != 0 {
				if s.archive.seen == nil {
					s.archive.seen = make(map[string]int)
				}
				s.archive.seen[it.Key] = p.source.page
			}
		}
		if g := it.group; g != nil && g.Expanded && g.First == it.Key {
			p.open = append(p.open, it.Key)
		}
	}
	s.replacePage(start, p.n, []Item{{Kind: KindHistoryPage, Key: p.marker}})
	p.n, p.cold = 1, true
	s.forgetImages()
}

// A page replacement shifts only the older prefix. Preserve the live
// offsets and invalidate cached layouts for retired rows. Release a freed
// prefix to itemHead so another read can reuse it immediately.
func (s *State) replacePage(start, old int, items []Item) {
	rows := s.Items
	delta := len(items) - old
	if delta > 0 {
		rows = s.itemHead.prepend(rows, items[:delta], true)
		copy(rows[:start], rows[delta:delta+start])
	} else if delta < 0 {
		copy(rows[-delta:], rows[:start])
		rows = s.itemHead.release(rows, -delta)
	}
	copy(rows[start:], items)
	// A single outlier run can be much larger than the steady window.
	// Return its backing arrays instead of retaining empty Item slots.
	if len(s.itemHead)+cap(rows) > 4*max(1024, len(rows)) {
		rows, s.itemHead = slices.Clone(rows), nil
		s.index.keys = nil
	}
	s.Items = rows
	s.index.first -= delta
	s.reindexPages()
}

func (s *State) reindexPages() {
	clear(s.index.keys)
	s.index.edits = new(itemEdits)
	s.index.prompts, s.index.promptHead = s.index.prompts[:0], nil
	for i := range s.Items {
		s.index.appendItem(&s.Items[i], i)
	}
	// A page changing the estimated distance below an anchor isn't
	// incoming output. Compare activity again from the next layout.
	s.anchorLayout.width = 0
}

// A rewind can leave a partial historical page. That page becomes the
// live suffix along with the next input. Its old source must never reload.
func (s *State) cutArchive(i int) {
	n := i
	pages := s.archive.pages
	for j, page := range slices.Backward(pages) {
		if n < page.n {
			pages = pages[j+1:]
			break
		}
		n -= page.n
	}
	dropped := len(s.archive.pages) - len(pages)
	if dropped == 0 {
		return
	}
	s.archive.next = nil
	s.archive.pages = slices.Clone(pages)
	for _, index := range []map[string]int{s.archive.cold, s.archive.seen} {
		for k, page := range index {
			if page <= dropped {
				delete(index, k)
				delete(s.archive.agents, k)
			} else {
				index[k] = page - dropped
			}
		}
	}
	s.index.first = 0
	for j := range s.archive.pages {
		src := *s.archive.pages[j].source
		src.page = j + 1
		s.archive.pages[j].source = &src
		s.index.first -= s.archive.pages[j].n
	}
	s.reindexPages()
}
