package state

import (
	"slices"

	"github.com/viktordanov/uah/internal/patch"
)

// ToolGroup is shared by adjacent routine calls and applied edits, or by
// the header and diff of one edit on its own. An independent sequence
// of notices uses the same fold. Keys remain stable when earlier history arrives.
// Only the reducer edits a group. The underlying items keep their order,
// output and IDs, so details can always show the original transcript.
type ToolGroup struct {
	First, Last string
	Count       int
	Counts      []ToolCount
	Notices     *NoticeSummary
	// Failed counts the calls that failed, Denied the rows of denials, and
	// Approved the rows of approvals and the auto-approved calls.
	Failed, Denied, Approved int
	// Added and Removed total the lines of the edits in the group.
	Added, Removed int
	Expanded       bool
	active         []string // unfinished calls in transcript order, even after history is prepended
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

// Edit reports a fold of one applied edit, it, rather than a group of
// calls: its header is the edit's summary and it opens on the diff.
func (g *ToolGroup) Edit(it *Item) bool { return g.Count == 1 && len(it.Diff) > 0 }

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
	// Run toggles the fold of a finished run whose header is Key, rather
	// than a group of calls.
	Run bool
}

// ToolGroup returns the group as shown in this view, nil for a plain row.
func (s *State) ToolGroup(it *Item) *ToolGroup {
	g := it.group
	if g == nil || s.Details || (s.NoToolGroups && g.Notices == nil) {
		return nil
	}
	if it.notice != nil && it.notice.config && g.Notices.ConfigSaves < 2 {
		return nil
	}
	if g.Count == 1 {
		// One call is a plain row, unless it is an edit, which folds on
		// its own; a routine notice after it goes with it either way.
		head := it
		if it.Key != g.First {
			if i, ok := s.index.at(g.First); ok {
				head = &s.Items[i]
			}
		}
		if len(head.Diff) == 0 {
			return nil
		}
	}

	return g
}

// groupLabel is what a group counts the call as (tools.go), or "" for a
// call that keeps its own row: a question, or an advisor call or agent
// action while its switch in /config is off.
func (s *State) groupLabel(it *Item) string {
	noun := toolNoun(it.Name)
	if (noun == nounAdvisor && s.NoAdvisorGroups) || (noun == nounAgent && s.NoAgentGroups) {
		return ""
	}

	return noun
}

// joinsCalls reports whether a call shares a group with the calls beside
// it. An applied edit does unless edits are kept apart.
func (s *State) joinsCalls(it *Item) bool {
	return it.Name != patch.ToolName || !s.NoEditGroups
}

// An auto-approval's note stays with its call: a folded group hides it,
// and an open group shows it under the call.
//
// A routine notice, such as a decision or a background shell's end,
// joins the group of calls before it as a row of its own (addToGroup).
func (s *State) groupable(it *Item) bool {
	if it.Kind == KindNotice {
		return it.Routine || it.notice != nil
	}
	if it.Kind != KindTool || len(it.Answers) > 0 {
		return false
	}
	if it.Name == patch.ToolName {
		return it.Tool == ToolOK && len(it.Diff) > 0 && it.ErrorLine == "" && it.Result == ""
	}

	return it.Tool != ToolStopped && it.Tool != "" && len(it.Diff) == 0 && s.groupLabel(it) != ""
}

// add counts an item's marks into the group, or takes them out.
func (g *ToolGroup) add(m marks, sign int) {
	g.Failed += sign * m.failed
	g.Denied += sign * m.denied
	g.Approved += sign * m.approved
}

// regroup rebuilds every group after a grouping setting changes. Open
// groups close, and every row is drawn again.
func (s *State) regroup() {
	for i := range s.archive.pages {
		s.archive.pages[i].open = nil
	}
	s.rebuildGroups(0, len(s.Items), false)
	for i := range s.Items {
		s.redrawn(i)
	}
}

// syncGroup runs after a call changes. A late approval can split one
// batch. Only that batch needs to be rebuilt.
func (s *State) syncGroup(i int, prior *ToolGroup, before marks) {
	it := &s.Items[i]
	if prior == nil {
		if s.groupable(it) {
			s.addToGroup(i, false)
		}

		return
	}
	if it.group == prior && s.groupable(it) {
		if it.Kind == KindNotice {
			return // a routine notice changed its text in place
		}
		// A search's stderr can arrive after its exit status, and an
		// approval or a denial before the call starts.
		after := it.marks()
		changed := after != before
		prior.add(before, -1)
		prior.add(after, 1)
		pos := slices.Index(prior.active, it.Key)
		if it.Tool == ToolOK || it.Tool == ToolFailed {
			if pos >= 0 {
				prior.active = slices.Delete(prior.active, pos, pos+1)
				prior.addCount(s.groupLabel(it), 1)
			}
			if pos >= 0 || changed {
				s.redrawn(s.Order(prior.First))
			}

			return
		}
		if changed {
			s.redrawn(s.Order(prior.First))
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
	var heads []int // skill lines outside the range that lose a call
	for i := start; i < end; i++ {
		if s.Items[i].group != nil {
			s.Items[i].group = nil
			s.redrawn(i)
		}
	}
	for i := start; i < end; i++ {
		if s.groupable(&s.Items[i]) {
			s.addToGroup(i, expanded)
		}
		// The separate compact skill line cannot cross a new boundary.
		// In particular, a stopped skill can have a finished sibling.
		if key := s.Items[i].MergedInto; key != "" {
			head, ok := s.index.at(key)
			if !ok || s.Items[i].group == nil || s.Items[i].group != s.Items[head].group {
				// Not through update, which would group the call again
				// mid-rebuild; renameSkills takes its name off the line.
				if ok && (head < start || head >= end) {
					heads = append(heads, head)
				}
				s.Items[i].MergedInto = ""
				s.redrawn(i)
			}
		}
	}
	s.renameSkills(start, end)
	for _, h := range heads {
		s.renameSkills(h, h+1)
	}
}

// renameSkills lists each joined skill line's names again from the calls
// still joined to it, after a call left without unmerging, such as a
// duplicate a page dropped.
func (s *State) renameSkills(start, end int) {
	for i := start; i < end && i < len(s.Items); i++ {
		head := &s.Items[i]
		if len(head.Group) == 0 {
			continue
		}
		names := []string{head.Label}
		j := i + 1
		for ; j < len(s.Items) && s.Items[j].Kind == KindTool && s.Items[j].Name == head.Name; j++ {
			if s.Items[j].MergedInto == head.Key { // a failed sibling between left the line
				names = append(names, s.Items[j].Label)
			}
		}
		for ; j < len(s.Items); j++ {
			// Past a call that is no longer a skill, a sibling gets its
			// own line back.
			if s.Items[j].MergedInto == head.Key {
				s.Items[j].MergedInto = ""
				s.redrawn(j)
			}
			if s.Items[j].Kind != KindTool {
				break
			}
		}
		if len(names) == 1 {
			names = nil
		}
		if !slices.Equal(names, head.Group) {
			head.Group = names
			s.redrawn(i)
		}
	}
}

func (s *State) addToGroup(i int, expanded bool) {
	it := &s.Items[i]
	if it.Kind == KindNotice {
		if it.notice != nil {
			s.addNoticeGroup(i, expanded)
			return
		}
		// A routine notice without calls before it keeps its own row.
		if left := s.groupBefore(i); left != nil {
			s.adopt(left, i)
		}

		return
	}
	it.group = &ToolGroup{First: it.Key, Last: it.Key, Count: 1, Expanded: expanded}
	if !s.joinsCalls(it) {
		s.adoptAfter(i) // an edit kept apart still holds its own decision
		return
	}
	for _, f := range it.Diff {
		it.group.Added, it.group.Removed = it.group.Added+f.Added, it.group.Removed+f.Removed
	}
	done := 1
	if it.Tool == ToolCalled || it.Tool == ToolRunning {
		it.group.active = []string{it.Key}
		done = 0
	}
	it.group.add(it.marks(), 1)
	it.group.addCount(s.groupLabel(it), done)
	if left := s.groupBefore(i); left != nil {
		s.joinGroups(left, it.group)
	}
	s.joinRight(i)
}

// joinRight takes in what follows call i: routine notices that stood
// alone, since nothing before them could hold them (an edit that became
// groupable only when it applied), and the group of calls after them.
func (s *State) joinRight(i int) {
	for j := i + 1; j < len(s.Items); j++ {
		it := &s.Items[j]
		g := s.Items[i].group
		switch {
		case !sameRun(it, &s.Items[i]):
			return
		case it.Kind == KindTurn, it.Kind == KindNotice && it.Level == LevelDebug, it.Kind == KindReasoning && !s.ShowReasoning:
			continue
		case it.Kind == KindNotice && it.Routine && it.group == nil:
			s.adopt(g, j)
		case it.Kind == KindTool && s.joinsCalls(it), it.Kind == KindNotice && it.Routine:
			if it.group != nil && it.group != g && !s.apart(it.group) {
				s.joinGroups(g, it.group)
			}

			return
		default:
			return
		}
	}
}

// adoptAfter takes the routine notices that stand alone after item i into
// its group, and nothing else.
func (s *State) adoptAfter(i int) {
	for j := i + 1; j < len(s.Items) && sameRun(&s.Items[j], &s.Items[i]); j++ {
		switch it := &s.Items[j]; {
		case it.Kind == KindTurn, it.Kind == KindNotice && it.Level == LevelDebug, it.Kind == KindReasoning && !s.ShowReasoning:
			continue
		case it.Kind == KindNotice && it.Routine && it.group == nil:
			s.adopt(s.Items[i].group, j)
		default:
			return
		}
	}
}

// apart reports whether g is an edit's own fold, which no call joins.
func (s *State) apart(g *ToolGroup) bool {
	i := s.Order(g.First)

	return i >= 0 && !s.joinsCalls(&s.Items[i])
}

// sameRun reports whether two items can share a group: a call ID a later
// run uses again stays out of the earlier run's calls around it.
func sameRun(a, b *Item) bool { return a.run == "" || b.run == "" || a.run == b.run }

// adopt makes routine notice i a row of group g, which counts its marks.
func (s *State) adopt(g *ToolGroup, i int) {
	it := &s.Items[i]
	if it.group == g {
		return // a rebuild that took it in from the call before it
	}
	it.group = g
	if s.Order(g.Last) < i {
		g.Last = it.Key
	}
	if m := it.marks(); m != (marks{}) {
		g.add(m, 1)
		s.redrawn(s.Order(g.First))
	}
	s.redrawn(i)
}

// Only visible updates separate routine calls within a run. groupBefore
// is the group of calls before item i that it can join, if any; joinRight
// looks the other way.
func (s *State) groupBefore(i int) *ToolGroup {
	for j := i - 1; j >= 0; j-- {
		it := &s.Items[j]
		switch {
		case !sameRun(it, &s.Items[i]):
			return nil
		case it.Kind == KindTurn, it.Kind == KindNotice && it.Level == LevelDebug, it.Kind == KindReasoning && !s.ShowReasoning:
			continue
		case it.Kind == KindTool && s.joinsCalls(it), it.Kind == KindNotice && it.Routine:
			if g := it.group; g != nil && s.apart(g) && s.Items[i].Kind != KindNotice {
				return nil // a call does not join an edit kept apart
			}

			return it.group
		case it.Kind == KindTool && it.group != nil && s.Items[i].Kind == KindNotice && s.apart(it.group):
			return it.group // a notice goes with the edit before it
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
		if g := s.groupAcross(i); g != nil {
			s.rebuildGroups(s.Order(g.First), s.Order(g.Last)+1, g.Expanded)
		}
	}

	return nil
}

// groupAcross is the group that spans item i, whatever its kind: an edit
// kept apart with a notice after i too.
func (s *State) groupAcross(i int) *ToolGroup {
	for j := i - 1; j >= 0; j-- {
		switch it := &s.Items[j]; {
		case it.Kind == KindTurn, it.Kind == KindNotice && it.Level == LevelDebug:
			continue
		case it.group != nil && s.Order(it.group.Last) > i:
			return it.group
		default:
			return nil
		}
	}

	return nil
}

// rejoinGroups repairs boundaries after text disappears. Stream resets
// only visit the suffix that contained the discarded text.
func (s *State) rejoinGroups(start int) {
	for i := start; i < len(s.Items); i++ {
		it := &s.Items[i]
		if it.Kind == KindNotice && it.Routine && it.group == nil {
			s.addToGroup(i, false) // a line that stood alone can join now
			continue
		}
		if it.group == nil || it.notice != nil || it.group.First != it.Key || !s.joinsCalls(it) {
			continue
		}
		if left := s.groupBefore(i); left != nil {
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
		Counts: left.Counts, Failed: left.Failed + right.Failed, Denied: left.Denied + right.Denied,
		Approved: left.Approved + right.Approved,
		Added:    left.Added + right.Added, Removed: left.Removed + right.Removed,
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
		// A single call's routine notices showed beside it; in a group
		// they show only when it is open.
		redraw := g.Expanded != joined.Expanded || g.Count == 1
		if g == keep && !redraw {
			continue
		}
		for i := first; i <= last; i++ {
			if s.Items[i].group != g {
				continue
			}
			s.Items[i].group = keep
			if i != first && redraw {
				s.redrawn(i)
			}
		}
	}
	*keep = joined
}

func (s *State) toggleToolGroup(e ToggleToolGroup) {
	if e.Run {
		s.toggleRunFold(e)

		return
	}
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
	// The header stays under the pointer, so a second click closes what
	// the first opened: the window keeps as many rows below it as before.
	// An opened group that runs past the bottom scrolls into view, as far
	// as the header at the top (window.go).
	s.Anchor = TextPos{}
	line := 1
	if f := s.RunFold(&s.Items[s.Order(g.First)]); f != nil && f.First == g.First {
		line = 2 // under its run's open fold
	}
	s.moveFrom = TextPos{Key: g.First, Line: line}
	s.moveLines, s.moveEdge = -max(0, e.Below), 0
	s.moveReveal = ""
	if g.Expanded {
		s.moveReveal = g.Last
	}
}
