package state

import (
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/session"
)

// RunFold is a finished run's work folded under one row, as Codex folds a
// turn: its calls, the agent's messages before the final answer, its
// reasoning and its routine notices, from after the user's message to
// before the final answer. Every other item between them, such as a
// question, a steering message or a warning, stays in view and leaves
// the fold whole around it. First is the item whose row carries the
// header, the fold's first item, drawn even when the view hides that
// item (a turn).
type RunFold struct {
	RunID    string
	First    string
	Expanded bool
	Wall     time.Duration
	// Calls sums the folded calls as a group of calls does, and Messages
	// counts the agent's messages among them.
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

// foldable lists the items a finished run folds. Anything else stays in
// view.
func foldable(it *Item) bool {
	switch it.Kind {
	case KindTool:
		return len(it.Answers) == 0 && it.Name != engine.QuestionToolName
	case KindAgent, KindReasoning, KindTurn:
		return true
	case KindAssistant:
		return !it.Final
	case KindNotice:
		// A message of uah's to the model (msg:), such as a subagent's
		// notification, is the agent's work; other notices, such as a
		// command's output or a subagent's question, stay.
		return it.Routine || it.Level == LevelDebug || strings.HasPrefix(it.Key, "msg:") && it.Level == session.LevelInfo
	}

	return false
}

// runSpan is the run's items that can fold, [lo, hi): from its start to
// before its final answer; end is its finish. The user's message is never
// foldable, whether it came before the run's start (live) or after it
// (replay). ok is false for a run that has not finished or ended without
// a final answer, which stays open, as Codex's does.
func (s *State) runSpan(runID string) (lo, hi, end int, ok bool) {
	start, ok := s.index.at("run:" + runID)
	if !ok {
		return 0, 0, 0, false
	}
	end, ok = s.index.at("done:" + runID)
	if !ok || end <= start || s.Items[end].Status == core.StatusRunning {
		return 0, 0, 0, false
	}
	lo, hi = start+1, -1
	for i := start + 1; i < end; i++ {
		if it := &s.Items[i]; it.Kind == KindAssistant && it.Final {
			hi = i
		}
	}

	return lo, hi, end, hi > lo
}

// foldRun folds a finished run's work again from scratch, keeping it open
// when it was. While a selection or a search match is in the run, the
// run waits to fold until both are gone (foldWaiting), so neither moves.
func (s *State) foldRun(runID string) {
	lo, hi, end, ok := s.runSpan(runID)
	if ok && s.marked(lo, hi) {
		if !slices.Contains(s.waitingFolds, runID) {
			s.waitingFolds = append(s.waitingFolds, runID)
		}

		return // what is folded stays folded until then
	}
	expanded := s.unfold(runID)
	if !ok {
		return
	}
	f := &RunFold{RunID: runID, Expanded: expanded, Wall: s.Items[end].Wall}
	folds := func(it *Item) bool {
		// A call ID a later run uses again keeps the earlier run's place.
		return foldable(it) && (it.run == "" || it.run == runID)
	}
	for i := lo; i < hi; i++ {
		it := &s.Items[i]
		if !folds(it) {
			continue
		}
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
		case KindNotice:
			f.Calls.add(it.marks(), 1) // a decision counts as it does in its group
		}
	}
	if f.Calls.Count == 0 {
		return // work without a call stays as it is
	}
	for i := lo; i < hi; i++ {
		if folds(&s.Items[i]) {
			if f.First == "" {
				f.First = s.Items[i].Key
			}
			s.setFoldOf(i, f)
		}
	}
}

// unfold takes the run's items out of its fold and reports whether the
// fold was open. A page holds whole runs, so the items are between the
// run's own two; without them, any item can be.
func (s *State) unfold(runID string) bool {
	lo, hi := 0, len(s.Items)
	if start, ok := s.index.at("run:" + runID); ok {
		if end, ok := s.index.at("done:" + runID); ok && end > start {
			lo, hi = start, end
		}
	}
	expanded := false
	for i := lo; i < hi; i++ {
		if f := s.Items[i].fold; f != nil && f.RunID == runID {
			expanded = expanded || f.Expanded
			s.setFoldOf(i, nil)
		}
	}

	return expanded
}

// setFoldOf puts item i in a fold, or takes it out with nil.
func (s *State) setFoldOf(i int, f *RunFold) {
	s.Items[i].fold = f
	s.Items[i].refolds++
	s.redrawn(i)
}

// marked reports whether the selection or a search match is in items
// [lo, hi). A selection covers the items between its ends.
func (s *State) marked(lo, hi int) bool {
	in := func(key string) bool {
		i, ok := s.index.at(key)

		return ok && i >= lo && i < hi
	}
	if sel := s.Selection; sel != nil {
		a, aok := s.index.at(sel.Anchor.Key)
		h, hok := s.index.at(sel.Head.Key)
		if aok && hok && min(a, h) < hi && max(a, h) >= lo || in(sel.Anchor.Key) || in(sel.Head.Key) {
			return true
		}
	}

	return s.Find != nil && slices.ContainsFunc(s.Find.Keys, in)
}

// foldWaiting folds the runs that waited on a selection or a search.
func (s *State) foldWaiting() {
	waiting := s.waitingFolds
	s.waitingFolds = nil
	for _, id := range waiting {
		s.foldRun(id)
	}
}

// refoldItem folds a folded item's run again after the item changed.
func (s *State) refoldItem(it *Item) {
	if f := it.fold; f != nil {
		s.foldRun(f.RunID)
	}
}

// refoldRange folds the runs in items [lo, hi) again, after a page joined
// the transcript and may have dropped calls it shares with a newer one.
func (s *State) refoldRange(lo, hi int) {
	for i := lo; i < hi && i < len(s.Items); i++ {
		if it := &s.Items[i]; it.Kind == KindRun {
			s.foldRun(it.RunID)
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
	s.setFold(f, !f.Expanded)
	s.Selection, s.click, s.pressed = nil, clicks{}, nil
	s.clearPendingScroll()
	s.Anchor = TextPos{}
	s.moveFrom = TextPos{Key: f.First, Line: 1}
	s.moveLines, s.moveEdge = -max(0, e.Below), 0
	s.moveReveal = ""
}

// setFold opens or closes a fold.
func (s *State) setFold(f *RunFold, open bool) {
	f.Expanded = open
	end, ok := s.index.at("done:" + f.RunID)
	if !ok {
		end = len(s.Items) - 1
	}
	for i := max(0, s.Order(f.First)); i <= end; i++ {
		if s.Items[i].fold == f {
			s.Items[i].refolds++
			s.redrawn(i)
		}
	}
}

// revealFolded opens the closed fold that hides an item, such as a
// message a search found.
func (s *State) revealFolded(key string) {
	i, ok := s.index.at(key)
	if !ok {
		return
	}
	if f := s.RunFold(&s.Items[i]); f != nil && !f.Expanded {
		s.setFold(f, true)
	}
}
