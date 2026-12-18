package state

import (
	"context"
	"errors"
	"hash/maphash"
	"slices"
	"strings"

	"github.com/viktordanov/uah/internal/session"
)

// HistorySource identifies an earlier page using the immutable cursor
// before it was read. The shell reads it off the update loop, as for the
// first visit. Only the reducer sets page and skip, before publication.
type HistorySource struct {
	Before   *session.HistoryCursor
	Count    int
	page     int
	skip     map[string]bool // keys shadowed by a newer page on first visit
	identity uint64
}

var pageSeed = maphash.MakeSeed()

// From ties a prepared page to the cursor which produced it. The reader
// verifies saved keys and message text before applying cached UI state to
// a second read. A repair or a replaced log needs a fresh session open.
func (e *HistoryPrepended) From(ctx context.Context, source *HistorySource, query string) error {
	e.source = source
	e.query = query
	needle := strings.ToLower(query)
	var h maphash.Hash
	h.SetSeed(pageSeed)
	for i := range e.prepared.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		it := &e.prepared.Items[i]
		h.WriteString(it.Key)
		h.WriteByte(0)
		h.WriteString(it.Text)
		h.WriteByte(0)
		if needle != "" && (it.Kind == KindUser || it.Kind == KindAssistant) &&
			!source.skip[it.Key] && strings.Contains(strings.ToLower(it.Text), needle) {
			e.matches = append(e.matches, it.Key)
		}
	}
	if source.page == 0 {
		source.identity = h.Sum64()
	} else if h.Sum64() != source.identity {
		return errors.New("saved messages changed during replay, reopen the session")
	}

	return nil
}

// Matches returns matching keys in the page's transcript order.
func (e HistoryPrepended) Matches() []string { return e.matches }

// Failure delivers an error for this read, leaving the cursor untouched.
func (s *HistorySource) Failure(err error) HistoryPrepended {
	return HistoryPrepended{source: s, Err: err}
}

// restorePage replaces only the marker. The first visit already counted
// the run, token totals and tool calls and established the context meter.
func (s *State) restorePage(e HistoryPrepended) (State, []Effect) {
	if s.archive.next != e.source {
		return *s, nil
	}
	if e.Err != nil {
		s.clearPendingScroll()
		s.Find, s.Backtrack, s.Status = nil, nil, ""
		s.ShowToast(historyFailure, s.Now)
		s.notice(session.LevelError, "Saved messages unavailable. "+e.Err.Error())

		return *s, nil
	}
	s.dismissHistoryFailure()
	span := &s.archive.pages[e.source.page-1]
	start := s.Order(span.marker)
	delete(s.archive.cold, span.marker)
	items := e.prepared.Items[:0]
	for _, it := range e.prepared.Items {
		if e.source.skip[it.Key] {
			continue
		}
		delete(s.archive.cold, it.Key)
		if agent, ok := s.archive.agents[it.Key]; ok {
			agent.fold, agent.refolds = it.fold, agent.refolds+1 // the fold the page was read into
			it = agent
			delete(s.archive.agents, it.Key)
		}
		if _, exists := s.index.at(it.Key); exists {
			continue
		}
		items = append(items, it)
	}
	s.replacePage(start, 1, items)
	span.n, span.cold = len(items), false
	if len(items) != len(e.prepared.Items) || s.groupingChanged(e.prepared) {
		s.rebuildGroups(start, start+len(items), false)
		s.refoldRange(start, start+len(items))
	}
	for i := start; i < start+len(items); i++ {
		it := &s.Items[i]
		if g := it.group; g != nil {
			if g.First == it.Key && slices.Contains(span.open, it.Key) {
				g.Expanded = true
			}
			if g.Expanded {
				s.redrawn(i)
			}
		}
		s.noteLinks(it)
		s.noteImages(it, false)
	}
	s.takeShells(e.prepared)
	s.retellShells()
	if s.Find != nil {
		s.revealFolded(s.Find.Key()) // a match read in with its page
	}
	s.continueScroll()
	if s.Find != nil && s.Find.leaving && s.Order(s.Find.Key()) >= 0 {
		s.leaveFind()
	}

	return *s, nil
}
