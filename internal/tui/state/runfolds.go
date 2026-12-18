package state

import (
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
)

// RunFold is a finished run's work folded under one row, as Codex folds a
// turn: its calls, the agent's updates and reasoning, and its routine
// notices. The user's messages and answers, the final answer, warnings and
// errors stay in view, and each one ends a fold, so a fold's items are
// contiguous: a run steered once folds twice, around the message. First
// is the item whose row carries the header, the fold's first item, drawn
// even when the view hides that item (a turn); Last is its last item.
type RunFold struct {
	RunID       string
	First, Last string
	Expanded    bool
	// Lead is the run's first fold, which says how long the run worked:
	// Wall.
	Lead bool
	Wall time.Duration
	// Calls sums the folded calls as a group of calls does, and Messages
	// counts the agent's messages between them.
	Calls    ToolGroup
	Messages int
}

// RunFold returns the fold an item is in as shown in this view, nil when
// the view shows every row.
func (s *State) RunFold(it *Item) *RunFold {
	if it.fold == nil || s.Details || s.NoRunFolds {
		return nil
	}

	return it.fold
}

// foldable reports whether a finished run's item folds.
func foldable(it *Item) bool {
	switch it.Kind {
	case KindTool:
		return len(it.Answers) == 0 && it.Name != engine.QuestionToolName && !it.ownRun
	case KindAgent, KindReasoning, KindTurn:
		return true
	case KindAssistant:
		return !it.Final
	case KindNotice:
		return it.Routine || it.Level == session.LevelInfo || it.Level == LevelDebug
	}

	return false
}

// foldRun folds a run that ended with a final answer. A run without one,
// interrupted or failed, stays open, as Codex's does. Only stretches with
// a call fold: an update alone between two messages stays a row.
func (s *State) foldRun(runID string) {
	start, ok := s.index.at("run:" + runID)
	if !ok {
		return
	}
	end, ok := s.index.at("done:" + runID)
	if !ok || end <= start || s.Items[end].Status == core.StatusRunning {
		return // a run saved before it finished stays open
	}
	final := false
	for i := start + 1; i < end && !final; i++ {
		final = s.Items[i].Kind == KindAssistant && s.Items[i].Final
	}
	if !final {
		return
	}
	lead := true
	first, last, calls := -1, -1, 0
	for i := start + 1; i <= end; i++ {
		it := &s.Items[i]
		if i < end && it.fold == nil && foldable(it) {
			if first < 0 {
				first = i // the header, drawn even on an item the view hides
			}
			last = i
			if it.Kind == KindTool {
				calls++
			}

			continue
		}
		if first >= 0 && calls > 0 {
			s.fold(runID, first, last, lead, s.Items[end].Wall)
			lead = false
		}
		first, last, calls = -1, -1, 0
	}
}

// fold puts items first through last under one header.
func (s *State) fold(runID string, first, last int, lead bool, wall time.Duration) {
	f := &RunFold{RunID: runID, First: s.Items[first].Key, Last: s.Items[last].Key, Lead: lead, Wall: wall}
	for i := first; i <= last; i++ {
		s.Items[i].fold = f
		s.Items[i].refolds++
		s.redrawn(i)
	}
	f.recount(s)
}

// recount sums the fold's calls and updates for its header.
func (f *RunFold) recount(s *State) {
	f.Calls, f.Messages = ToolGroup{}, 0
	first := s.Order(f.First)
	if first < 0 {
		return
	}
	for i := first; i < len(s.Items); i++ {
		it := &s.Items[i]
		if it.fold == f {
			switch it.Kind {
			case KindTool:
				f.Calls.Count++
				f.Calls.addCount(toolNoun(it.Name), 1)
				f.Calls.add(it.marks(), 1)
				if it.Name == patch.ToolName {
					for _, d := range it.Diff {
						f.Calls.Added, f.Calls.Removed = f.Calls.Added+d.Added, f.Calls.Removed+d.Removed
					}
				}
			case KindAssistant:
				f.Messages++
			}
		}
		if it.Key == f.Last {
			return
		}
	}
}

// toggleRunFold opens or closes a finished run's fold from its header,
// keeping the header under the pointer as a group of calls does.
func (s *State) toggleRunFold(e ToggleToolGroup) {
	i, ok := s.index.at(e.Key)
	if !ok || !s.CanScrollTranscript() {
		return
	}
	f := s.RunFold(&s.Items[i])
	if f == nil || f.First != e.Key {
		return
	}
	s.setFold(f, i, !f.Expanded)
	s.Selection, s.click, s.pressed = nil, clicks{}, nil
	s.clearPendingScroll()
	s.Anchor = TextPos{}
	s.moveFrom = TextPos{Key: f.First, Line: 1}
	s.moveLines, s.moveEdge = -max(0, e.Below), 0
	s.moveReveal = ""
}

// setFold opens or closes the fold whose header is item i.
func (s *State) setFold(f *RunFold, i int, open bool) {
	f.Expanded = open
	for j := i; j < len(s.Items); j++ {
		if s.Items[j].fold == f {
			s.Items[j].refolds++
			s.redrawn(j)
		}
		if s.Items[j].Key == f.Last {
			break
		}
	}
}

// revealFolded opens the closed fold that hides an item, such as an
// update a search found.
func (s *State) revealFolded(key string) {
	i, ok := s.index.at(key)
	if !ok {
		return
	}
	f := s.RunFold(&s.Items[i])
	if f == nil || f.Expanded {
		return // the header's own row is its fold's
	}
	if first, ok := s.index.at(f.First); ok && first <= i {
		s.setFold(f, first, true)
	}
}

// refoldRange checks the folds in items [lo, hi) after a page joined the
// transcript without the calls it shares with a newer one: a fold built
// on the page can name a call that is now the newer run's. A fold whose
// header and last item are still its own, with nothing else between,
// stays, so a run cut short by a rewind keeps the fold it had; the runs
// of the others fold again. Groups are rebuilt for the same reason
// (rebuildGroups).
func (s *State) refoldRange(lo, hi int) {
	broken, seen := map[string]bool{}, map[*RunFold]bool{}
	for i := lo; i < hi; i++ {
		f := s.Items[i].fold
		if f == nil || seen[f] {
			continue
		}
		seen[f] = true
		if !s.whole(f) {
			broken[f.RunID] = true

			continue
		}
		f.recount(s) // a dropped duplicate inside it took its counts along
		if f.Calls.Count == 0 {
			broken[f.RunID] = true
		}
	}
	for id := range broken {
		s.refoldRun(id)
	}
}

// whole reports whether a fold's items are its own from its header to its
// last item.
func (s *State) whole(f *RunFold) bool {
	first, ok := s.index.at(f.First)
	if !ok {
		return false
	}
	last, ok := s.index.at(f.Last)
	if !ok || last < first {
		return false
	}
	for i := first; i <= last; i++ {
		if s.Items[i].fold != f {
			return false
		}
	}

	return true
}

// refoldRun folds a run again from its items, after one changed what it
// is (a call ID used again by a question) or a page changed which items
// it has. Items left with a fold of the run that no longer exists, such
// as a dropped duplicate's neighbors, are freed first.
func (s *State) refoldRun(runID string) {
	for i := range s.Items {
		if f := s.Items[i].fold; f != nil && f.RunID == runID {
			s.Items[i].fold = nil
			s.Items[i].refolds++
			s.redrawn(i)
		}
	}
	s.foldRun(runID)
}

// recountFold redraws a fold's header after one of its items changed,
// such as a background shell that ended after its run.
func (s *State) recountFold(it *Item) {
	if f := it.fold; f != nil {
		f.recount(s)
		if i := s.Order(f.First); i >= 0 {
			s.redrawn(i)
		}
	}
}
