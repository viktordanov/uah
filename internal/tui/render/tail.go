package render

import (
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/state"
)

// Interior blocks have stable offsets across prepends. The two edges
// stay cheap to count directly as the anchor moves or the tail grows.
const tailBlockSize = 64

// With a power-of-two block size, clearing the low bits rounds down
// to the block boundary even for negative offsets.
func blockStart(offset int) int { return offset &^ (tailBlockSize - 1) }

type tailSum struct{ rows, items, versions, output, completions int }

func (s *tailSum) add(other tailSum) {
	s.rows += other.rows
	s.items += other.items
	s.completions += other.completions
	s.versions += other.versions
	s.output += other.output
}

// tailCache keeps one running sum for the complete blocks in [first,end).
// An unchanged frame reads that sum without visiting the blocks. An edit
// or a newly measured height removes just its block until the next draw.
type tailCache struct {
	first, end int
	blocks     map[int]tailSum
	total      tailSum
	dirty      []int
}

func (t *tailCache) remove(at int) {
	old := t.blocks[at]
	delete(t.blocks, at)
	t.total.rows -= old.rows
	t.total.items -= old.items
	t.total.completions -= old.completions
	t.total.versions -= old.versions
	t.total.output -= old.output
}

func (t *tailCache) invalidate(offset int) {
	at := blockStart(offset)
	if _, ok := t.blocks[at]; ok {
		t.remove(at)
		t.dirty = append(t.dirty, at)
	}
}

// tailBelow uses estimated heights for distant items. Partial blocks
// include the last item even at a boundary, so streaming at the end
// rarely needs to touch the map.
func (v *viewport) tailBelow(start int) tailSum {
	origin := v.s.ItemOffset(0)
	first := blockStart(origin + start + tailBlockSize - 1)
	end := blockStart(origin + len(v.s.Items) - 1)
	if first >= end {
		return v.countTail(start, len(v.s.Items))
	}
	t := &v.c.tail
	if t.blocks == nil || first >= t.end || end < t.end {
		*t = tailCache{first: first, end: first, blocks: make(map[int]tailSum, (end-first)/tailBlockSize)}
	}
	fill := func(at int) {
		i := at - origin
		block := v.countTail(i, i+tailBlockSize)
		t.blocks[at] = block
		t.total.add(block)
	}
	for t.first < first {
		t.remove(t.first)
		t.first += tailBlockSize
	}
	for t.first > first {
		t.first -= tailBlockSize
		fill(t.first)
	}
	for t.end < end {
		fill(t.end)
		t.end += tailBlockSize
	}
	for _, at := range t.dirty {
		if at >= first {
			fill(at)
		}
	}
	t.dirty = t.dirty[:0]
	sum := t.total
	sum.add(v.countTail(start, first-origin))
	sum.add(v.countTail(end-origin, len(v.s.Items)))

	return sum
}

func (v *viewport) countTail(start, end int) tailSum {
	var sum tailSum
	for i := start; i < end; i++ {
		sum.include(v.s, &v.s.Items[i], v.height(i))
	}

	return sum
}

func (sum *tailSum) include(s *state.State, it *state.Item, h int) {
	sum.rows += h
	if !s.TranscriptVisible(it) {
		return
	}
	// One visible entry counts even when it has no text, such as a
	// run end or an image-only message. Its line count is immaterial.
	sum.items++
	// A new call also counts when it changes only the number on a
	// collapsed header below the window.
	if f := s.RunFold(it); f != nil && !f.Expanded {
		// A closed run's header stands for its calls, a group's too.
		sum.items += f.Calls.Count + f.Messages
		sum.output += f.Calls.Failed + f.Calls.Denied + f.Calls.Approved
	} else if g := s.ToolGroup(it); g != nil && !g.Expanded {
		sum.items += g.Count - 1
		sum.output += g.Failed + g.Denied + g.Approved
	}
	if it.ShowsCompletion(s.Details) {
		sum.completions++
	}
	sum.output += len(it.Text) + len(it.Diff) + len(it.Result) + len(it.ErrorLine) + len(it.Answers) + len(it.Note)
	switch it.Kind {
	case state.KindAssistant, state.KindReasoning:
		// A replacement of the same size can wrap differently.
		// Exclude status-only edits to other kinds of item.
		sum.versions += it.ActivityVersion()
	case state.KindAgent:
		if s.Details {
			sum.output += len(it.Sub)
		}
		if it.Detail == engine.AgentErrored && it.Agent != nil {
			sum.output += len(it.Agent.Message)
		}
	case state.KindShell:
		sum.output += max(it.ShellBytes, len(it.Detail))
	case state.KindTool:
		sum.output += len(it.Name) // a new call can have no text
		// A failed call can supply its reason in Detail alone.
		// Keep its contribution if a separate ErrorLine follows.
		if it.Tool == state.ToolFailed && it.Detail != genericToolFailure && !it.NoMatches() && len(it.Diff) == 0 {
			sum.output += len(it.Detail)
		}
	case state.KindReview:
		// A review changes only on progress or completion. Its
		// version keeps growing as steps change in place, reach
		// the cap or give way to a shorter verdict.
		sum.output += it.ActivityVersion()
	}
}
