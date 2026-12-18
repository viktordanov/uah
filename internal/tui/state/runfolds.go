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
	end, ok = s.index.at("done:" + runID)
	if !ok || s.Items[end].Status == core.StatusRunning {
		return 0, 0, 0, false
	}
	start, ok := s.index.at("run:" + runID)
	if !ok {
		// A /clear during the run took its start: what is left starts
		// at its first item.
		start = slices.IndexFunc(s.Items[:end], func(it Item) bool { return it.run == "run:"+runID }) - 1
		if start < -1 {
			return 0, 0, 0, false
		}
	}
	if end <= start {
		return 0, 0, 0, false
	}
	lo, hi = start+1, -1
	for i := start + 1; i < end; i++ {
		switch it := &s.Items[i]; {
		case it.Kind == KindAssistant && it.Final:
			hi = i
		case it.Kind == KindTurn:
			hi = -1 // the model went on after that answer (a goal's continuation)
		}
	}

	return lo, hi, end, hi > lo
}

// foldRun folds a finished run's work again from scratch, keeping it open
// when it was. While a selection or a search match is in the run, the
// run waits to fold until both are gone (foldWaiting), so neither moves.
func (s *State) foldRun(runID string) { s.refold(runID, false) }

// refold is foldRun; now folds even under a selection or a search, for
// items just read in or cut, which nothing on screen showed folded.
func (s *State) refold(runID string, now bool) {
	lo, hi, end, ok := s.runSpan(runID)
	if ok && !now && s.marked(lo, end+1) { // the final answer too
		if !slices.Contains(s.waitingFolds, runID) {
			s.waitingFolds = append(s.waitingFolds, runID)
		}

		return // what is folded stays folded until then
	}
	var f *RunFold
	if ok {
		f = s.planFold(runID, lo, hi, end)
	}
	if s.sameFold(runID, f, lo, hi) {
		return // the same items: only the header's counts can change
	}
	expanded := s.unfold(runID)
	if f == nil {
		return
	}
	f.Expanded = expanded
	for i := lo; i < hi; i++ {
		if s.foldsIn(&s.Items[i], runID) {
			s.setFoldOf(i, f)
		}
	}
}

// foldsIn reports whether the run folds the item. A call ID a later run
// uses again keeps the earlier run's place, and an answer the model went
// on from is a message like others.
func (s *State) foldsIn(it *Item, runID string) bool {
	return (foldable(it) || it.Kind == KindAssistant) && (it.run == "" || it.run == "run:"+runID)
}

// planFold is the fold of the run's items [lo, hi), not yet set on them,
// or nil for work without a call, which stays as it is.
func (s *State) planFold(runID string, lo, hi, end int) *RunFold {
	f := &RunFold{RunID: runID, Wall: s.Items[end].Wall}
	for i := lo; i < hi; i++ {
		if s.foldsIn(&s.Items[i], runID) {
			f.count(&s.Items[i])
		}
	}
	if f.Calls.Count == 0 {
		return nil
	}
	head := s.foldHead(lo, hi)
	for i := lo; i < hi; i++ {
		if it := &s.Items[i]; s.foldsIn(it, runID) && i >= head {
			f.First = it.Key

			break
		}
	}

	return f
}

// sameFold updates the run's fold in place, and reports so, when planned
// folds the very items it folds under the same header: as when a row in a
// finished run changes, such as a subagent's that still works. Then no
// row is drawn again, but the header when its counts changed.
func (s *State) sameFold(runID string, planned *RunFold, lo, hi int) bool {
	if planned == nil {
		return false
	}
	var old *RunFold
	from, to := s.foldRange(runID)
	for i := from; i < to; i++ {
		it := &s.Items[i]
		in := i >= lo && i < hi && s.foldsIn(it, runID)
		has := it.fold != nil && it.fold.RunID == runID
		if in != has || has && old != nil && it.fold != old {
			return false
		}
		if has {
			old = it.fold
		}
	}
	if old == nil || old.First != planned.First {
		return false
	}
	if old.Wall != planned.Wall || !sameCounts(&old.Calls, &planned.Calls) || old.Messages != planned.Messages {
		old.Wall, old.Calls, old.Messages = planned.Wall, planned.Calls, planned.Messages
		if i, ok := s.index.at(old.First); ok {
			s.redrawn(i)
		}
	}

	return true
}

// sameCounts reports whether two folds' calls count the same.
func sameCounts(a, b *ToolGroup) bool {
	return a.Count == b.Count && a.Failed == b.Failed && a.Denied == b.Denied && a.Approved == b.Approved &&
		a.Added == b.Added && a.Removed == b.Removed && slices.Equal(a.Counts, b.Counts)
}

// count adds a folded item to the header's counts.
func (f *RunFold) count(it *Item) {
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

// foldHead is where in items [lo, hi) the header can start: after the
// user's message, which a replay puts after the run's start and anything
// uah sent the model with it; live, it comes before the run. A message
// after the first turn started steers, and does not move the header.
func (s *State) foldHead(lo, hi int) int {
	for i := lo; i < hi && s.Items[i].Kind != KindTool && s.Items[i].Kind != KindTurn; i++ {
		if s.Items[i].Kind == KindUser {
			return i + 1
		}
	}

	return lo
}

// unfold takes the run's items out of its fold and reports whether the
// fold was open. A page holds whole runs, so the items are between the
// run's own two; without them, any item can be.
func (s *State) unfold(runID string) bool {
	lo, hi := s.foldRange(runID)
	expanded := false
	for i := lo; i < hi; i++ {
		if f := s.Items[i].fold; f != nil && f.RunID == runID {
			expanded = expanded || f.Expanded
			s.setFoldOf(i, nil)
		}
	}

	return expanded
}

// foldRange is where the run's folded items can be: between the run's
// own two items, as a page holds whole runs; without them, anywhere.
func (s *State) foldRange(runID string) (lo, hi int) {
	if start, ok := s.index.at("run:" + runID); ok {
		if end, ok := s.index.at("done:" + runID); ok && end > start {
			return start, end
		}
	}

	return 0, len(s.Items)
}

// setFoldOf puts item i in a fold, or takes it out with nil. A view that
// shows no folds (details, or folds off) draws nothing of it, so nothing
// is drawn again; a change of either draws the transcript anew.
func (s *State) setFoldOf(i int, f *RunFold) {
	s.Items[i].fold = f
	if !s.Details && !s.NoRunFolds {
		s.Items[i].refolds++
		s.redrawn(i)
	}
}

// marked reports whether the selection or a search match is in items
// [lo, hi). A selection covers the items between its ends.
func (s *State) marked(lo, hi int) bool {
	in := func(key string) bool {
		i, ok := s.index.at(key)

		return ok && i >= lo && i < hi
	}
	if sel := s.Selection; sel != nil {
		a, h := s.Order(sel.Anchor.Key), s.Order(sel.Head.Key) // the banner is -1
		if a >= -1 && h >= -1 && min(a, h) < hi && max(a, h) >= lo || in(sel.Anchor.Key) || in(sel.Head.Key) {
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
			s.refold(it.RunID, true)
		}
	}
}

// refoldCut folds again the runs whose folds a rewind cut into: a run
// that lost its end or its final answer opens.
func (s *State) refoldCut() {
	var runs []string
	for i := range s.Items {
		if f := s.Items[i].fold; f != nil && !slices.Contains(runs, f.RunID) {
			runs = append(runs, f.RunID)
		}
	}
	for _, id := range runs {
		s.refold(id, true)
	}
	s.waitingFolds = slices.DeleteFunc(s.waitingFolds, func(id string) bool {
		_, ok := s.index.at("done:" + id)

		return !ok
	})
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
	start, end := 0, len(s.Items)-1
	if i, ok := s.index.at("run:" + f.RunID); ok {
		start = i
	}
	if i, ok := s.index.at("done:" + f.RunID); ok {
		end = i
	}
	for i := start; i <= end; i++ {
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
