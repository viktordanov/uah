package state

import (
	"math"
	"slices"

	"github.com/viktordanov/uah/internal/patch"
)

// ToolGroup is shared by adjacent routine calls, or by the header
// and diff of one edit. Keys remain stable when earlier history arrives.
// Only the reducer edits a group. The underlying items keep their order,
// output and IDs, so details can always show the original transcript.
type ToolGroup struct {
	First, Last string
	Count       int
	Counts      []ToolCount
	Failed      int
	Expanded    bool
	active      []string // unfinished calls in transcript order, even after history is prepended
}

// ToolCount reserves a place on the header at the first call of each
// kind. Finishing a parallel call changes its count, never its position.
type ToolCount struct {
	Label string
	Done  int
}

func (g *ToolGroup) addCount(label string, done int) {
	for i := range g.Counts {
		if g.Counts[i].Label == label {
			g.Counts[i].Done += done

			return
		}
	}
	g.Counts = append(g.Counts, ToolCount{Label: label, Done: done})
}

// Active counts the calls that have yet to finish.
func (g *ToolGroup) Active() int { return len(g.active) }

// ActiveCommand prefers the first running tool over a call waiting to
// start. Expanded groups draw each call on its own row instead.
func (s *State) ActiveCommand(g *ToolGroup) *Item {
	if g == nil || g.Expanded {
		return nil
	}
	var waiting *Item
	for _, key := range g.active {
		it := &s.Items[s.Order(key)]
		if it.Tool == ToolRunning {
			return it
		}
		if waiting == nil {
			waiting = it
		}
	}

	return waiting
}

// ToggleToolGroup is a click on the header identified by Key. Below is
// the number of transcript rows between it and the bottom of the window.
type ToggleToolGroup struct {
	Key   string
	Below int
}

// ToolGroup returns the group as shown in this view, nil for a plain row.
func (s *State) ToolGroup(it *Item) *ToolGroup {
	g := it.group
	if g == nil || s.Details || s.NoToolGroups {
		return nil
	}
	if g.Count == 1 && len(it.Diff) == 0 {
		return nil
	}

	return g
}

func (it *Item) groupLabel() string {
	switch it.Name {
	case BashToolName:
		return "command"
	case toolSkill:
		return "skill"
	case ComputerUseToolName:
		return "Computer Use call"
	}
	if isMCP(it.Name) {
		return "MCP call"
	}

	return ""
}

// An approval note stays with its call: a folded group hides it, and an
// open group shows it under the call.
func (it *Item) groupable() bool {
	if it.Kind != KindTool || len(it.Answers) > 0 {
		return false
	}
	if it.Name == patch.ToolName {
		return it.Tool == ToolOK && len(it.Diff) > 0 && it.ErrorLine == "" && it.Result == ""
	}

	return it.Tool != ToolStopped && it.Tool != "" && it.Verb != verbBackground && len(it.Diff) == 0 && it.groupLabel() != ""
}

// syncGroup runs after a call changes. A late approval can split one
// batch. Only that batch needs to be rebuilt.
func (s *State) syncGroup(i int, prior *ToolGroup, failures int) {
	it := &s.Items[i]
	if prior == nil {
		if it.groupable() {
			s.addToGroup(i, false)
		}

		return
	}
	if it.group == prior && it.groupable() {
		pos := slices.Index(prior.active, it.Key)
		if it.Tool == ToolOK || it.Tool == ToolFailed {
			if pos >= 0 {
				prior.active = slices.Delete(prior.active, pos, pos+1)
				prior.addCount(it.groupLabel(), 1)
			}
			// A search's stderr can arrive after its exit status.
			delta := it.failureCount() - failures
			prior.Failed += delta
			if pos >= 0 || delta != 0 {
				s.redrawn(s.Order(prior.First))
			}

			return
		}
		if pos >= 0 {
			return // already tracked, e.g. a waiting command just started
		}
	}
	s.rebuildGroups(s.Order(prior.First), s.Order(prior.Last)+1, prior.Expanded)
}

// A run can end with many calls in flight. Expose all the stopped
// calls at once so the remaining calls need regrouping only once.
func (s *State) stopCommands(g *ToolGroup) {
	for _, key := range g.active {
		i := s.Order(key)
		s.Items[i].Tool, s.Items[i].Detail = ToolStopped, "stopped"
		s.edited(i)
	}
	s.rebuildGroups(s.Order(g.First), s.Order(g.Last)+1, g.Expanded)
}

func (s *State) rebuildGroups(start, end int, expanded bool) {
	for i := start; i < end; i++ {
		if s.Items[i].group != nil {
			s.Items[i].group = nil
			s.redrawn(i)
		}
	}
	for i := start; i < end; i++ {
		if s.Items[i].groupable() {
			s.addToGroup(i, expanded)
		}
		// The separate compact skill line cannot cross a new boundary.
		// In particular, a stopped skill can have a finished sibling.
		if key := s.Items[i].MergedInto; key != "" {
			head, ok := s.index.at(key)
			if !ok || s.Items[i].group == nil || s.Items[i].group != s.Items[head].group {
				s.unmerge(s.Items[i].Key)
			}
		}
	}
}

func (s *State) addToGroup(i int, expanded bool) {
	it := &s.Items[i]
	it.group = &ToolGroup{First: it.Key, Last: it.Key, Count: 1, Expanded: expanded}
	if it.Name == patch.ToolName {
		return
	}
	done := 1
	if it.Tool == ToolCalled || it.Tool == ToolRunning {
		it.group.active = []string{it.Key}
		done = 0
	}
	it.group.Failed = it.failureCount()
	it.group.addCount(it.groupLabel(), done)
	if left := s.adjacentGroup(i, -1); left != nil {
		s.joinGroups(left, it.group)
	}
	if right := s.adjacentGroup(i, 1); right != nil {
		s.joinGroups(it.group, right)
	}
}

// Only visible updates separate routine calls within a run.
func (s *State) adjacentGroup(i, dir int) *ToolGroup {
	for j := i + dir; j >= 0 && j < len(s.Items); j += dir {
		it := &s.Items[j]
		switch {
		case it.Kind == KindTurn, it.Kind == KindNotice && it.Level == LevelDebug, it.Kind == KindReasoning && !s.ShowReasoning:
			continue
		case it.Kind == KindTool && it.Name != patch.ToolName:
			return it.group
		default:
			return nil
		}
	}

	return nil
}

// Showing reasoning splits only the groups that crossed a summary.
// Hiding it joins the two sides again in transcript order.
func cmdReasoning(s *State, _ string) []Effect {
	s.ShowReasoning = !s.ShowReasoning
	if !s.ShowReasoning {
		s.rejoinGroups(0)

		return nil
	}
	for i := range s.Items {
		if s.Items[i].Kind != KindReasoning {
			continue
		}
		if g := s.adjacentGroup(i, -1); g != nil && s.Order(g.Last) > i {
			s.rebuildGroups(s.Order(g.First), s.Order(g.Last)+1, g.Expanded)
		}
	}

	return nil
}

// rejoinGroups repairs boundaries after text disappears. Stream resets
// only visit the suffix that contained the discarded text.
func (s *State) rejoinGroups(start int) {
	for i := start; i < len(s.Items); i++ {
		it := &s.Items[i]
		if it.group == nil || it.group.First != it.Key || it.Name == patch.ToolName {
			continue
		}
		if left := s.adjacentGroup(i, -1); left != nil {
			s.joinGroups(left, it.group)
		}
	}
}

// A parallel batch can finish in any order. Repoint the smaller side,
// so adding another call at either end takes constant work. Each
// former header changes, even when both groups were already open.
func (s *State) joinGroups(left, right *ToolGroup) {
	joined := ToolGroup{
		First: left.First, Last: right.Last, Count: left.Count + right.Count,
		Counts: left.Counts, Failed: left.Failed + right.Failed,
		Expanded: left.Expanded || right.Expanded,
		active:   append(left.active, right.active...),
	}
	for _, count := range right.Counts {
		joined.addCount(count.Label, count.Done)
	}
	keep, move := left, right
	if move.Count > keep.Count {
		keep, move = move, keep
	}
	for _, g := range []*ToolGroup{keep, move} {
		first, last := s.Order(g.First), s.Order(g.Last)
		s.redrawn(first)
		if g == keep && g.Expanded == joined.Expanded {
			continue
		}
		for i := first; i <= last; i++ {
			if s.Items[i].group != g {
				continue
			}
			s.Items[i].group = keep
			if i != first && g.Expanded != joined.Expanded {
				s.redrawn(i)
			}
		}
	}
	*keep = joined
}

func (s *State) toggleToolGroup(e ToggleToolGroup) {
	i, ok := s.index.at(e.Key)
	if !ok || !s.CanScrollTranscript() {
		return
	}
	g := s.ToolGroup(&s.Items[i])
	if g == nil || g.First != e.Key {
		return
	}
	g.Expanded = !g.Expanded
	last := s.Order(g.Last)
	for j := i; j <= last; j++ {
		if s.Items[j].group == g {
			s.redrawn(j)
		}
	}
	s.Selection, s.click, s.pressed = nil, clicks{}, nil
	s.clearPendingScroll()
	if len(s.Items[i].Diff) == 0 {
		// Keep following the tail, or keep the same bottom row while
		// reading history. Layout then scrolls by the exact height added.
		// If the header itself was the bottom row, follow the last call
		// instead. The viewport clamps the line to its last physical row.
		if g.Expanded && s.Anchor.Key == g.First {
			s.Anchor = TextPos{}
			s.moveFrom = TextPos{Key: g.Last, Line: math.MaxInt}
			s.moveLines, s.moveEdge = 0, 0
		}

		return
	}
	// A file edit opens at the start of its diff.
	s.Anchor = TextPos{}
	s.moveFrom = TextPos{Key: g.First, Line: 1}
	s.moveLines, s.moveEdge = -max(0, e.Below), 0
}
