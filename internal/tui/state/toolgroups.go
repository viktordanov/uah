package state

import (
	"math"
	"slices"

	"github.com/viktordanov/uah/internal/patch"
)

// ToolGroup is shared by adjacent foreground commands, or by the header
// and diff of one edit. Keys remain stable when earlier history arrives.
// Only the reducer edits a group. The underlying items keep their order,
// output and IDs, so details can always show the original transcript.
type ToolGroup struct {
	First, Last    string
	Count          int
	Expanded       bool
	spansReasoning bool
	active         []string // unfinished calls in transcript order, even after history is prepended
}

// Active counts the commands that have yet to finish.
func (g *ToolGroup) Active() int { return len(g.active) }

// ActiveCommand prefers the first running command over a call waiting to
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
	if g == nil || s.Details || s.NoToolGroups || (s.ShowReasoning && g.spansReasoning) {
		return nil
	}
	if g.Count == 1 && len(it.Diff) == 0 {
		return nil
	}

	return g
}

func (it *Item) groupable() bool {
	if it.Kind != KindTool || it.Note != "" || it.ErrorLine != "" || it.Result != "" || len(it.Answers) > 0 {
		return false
	}
	switch it.Name {
	case toolBash:
		return (it.Tool == ToolOK || it.Tool == ToolCalled || it.Tool == ToolRunning) && it.Verb != verbBackground && len(it.Diff) == 0
	case patch.ToolName:
		return it.Tool == ToolOK && len(it.Diff) > 0
	}

	return false
}

// syncGroup runs after a call changes. A late approval or failure can
// split one batch. Only that batch needs to be rebuilt.
func (s *State) syncGroup(i int, prior *ToolGroup) {
	it := &s.Items[i]
	if prior == nil {
		if it.groupable() {
			s.addToGroup(i, false)
		}

		return
	}
	if it.group == prior && it.groupable() {
		pos := slices.Index(prior.active, it.Key)
		if it.Tool == ToolOK {
			if pos >= 0 {
				prior.active = slices.Delete(prior.active, pos, pos+1)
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

// A run can end with many commands in flight. Expose all the stopped
// calls at once so the remaining successes need regrouping only once.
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
	}
}

func (s *State) addToGroup(i int, expanded bool) {
	it := &s.Items[i]
	it.group = &ToolGroup{First: it.Key, Last: it.Key, Count: 1, Expanded: expanded}
	if it.Name != toolBash {
		return
	}
	if it.Tool != ToolOK {
		it.group.active = []string{it.Key}
	}
	if left, reason := s.adjacentCommands(i, -1); left != nil {
		s.joinCommands(left, it.group, reason)
	}
	if right, reason := s.adjacentCommands(i, 1); right != nil {
		s.joinCommands(it.group, right, reason)
	}
}

// Turns and debug notices are invisible in compact mode. A batch that
// spans a hidden reasoning summary opens up when /reasoning shows it.
func (s *State) adjacentCommands(i, dir int) (*ToolGroup, bool) {
	reason := false
	for j := i + dir; j >= 0 && j < len(s.Items); j += dir {
		it := &s.Items[j]
		switch {
		case it.Kind == KindTurn || (it.Kind == KindNotice && it.Level == LevelDebug):
		case it.Kind == KindReasoning:
			reason = true
		case it.Kind == KindTool && it.Name == toolBash:
			return it.group, reason
		default:
			return nil, false
		}
	}

	return nil, false
}

// A parallel batch can finish in any order. Repoint the smaller side,
// so adding another command at either end takes constant work. Each
// former header changes, even when both groups were already open.
func (s *State) joinCommands(left, right *ToolGroup, reason bool) {
	joined := ToolGroup{
		First: left.First, Last: right.Last, Count: left.Count + right.Count,
		Expanded:       left.Expanded || right.Expanded,
		active:         append(left.active, right.active...),
		spansReasoning: reason || left.spansReasoning || right.spansReasoning,
	}
	keep, move := left, right
	if move.Count > keep.Count {
		keep, move = move, keep
	}
	for _, g := range []*ToolGroup{keep, move} {
		first, last := s.Order(g.First), s.Order(g.Last)
		s.redrawn(first)
		if g == keep && g.Expanded == joined.Expanded && g.spansReasoning == joined.spansReasoning {
			continue
		}
		for i := first; i <= last; i++ {
			if s.Items[i].group != g {
				continue
			}
			s.Items[i].group = keep
			if i != first && (g.Expanded != joined.Expanded || g.spansReasoning != joined.spansReasoning) {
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
