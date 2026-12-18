package state

import "slices"

// itemPositions stores offsets from the first row of the initial page.
// An earlier page gets negative offsets. Only the origin changes for
// existing rows, so no existing key needs reindexing at a page boundary.
type itemPositions struct {
	first int
	keys  map[string]int
	edits *itemEdits
	// User messages and run ends delimit the prompt for a row. Their
	// offsets stay sorted across page prepends.
	prompts    []int
	promptHead frontSpace[int]
}

func (p *itemPositions) at(key string) (int, bool) {
	offset, ok := p.keys[key]
	if !ok {
		return 0, false
	}

	return offset - p.first, true
}

func (p *itemPositions) set(key string, i int) {
	if p.keys == nil {
		p.keys = make(map[string]int)
		p.edits = new(itemEdits)
	}
	p.keys[key] = p.first + i
}

func (p *itemPositions) appendItem(it *Item, i int) {
	p.set(it.Key, i)
	if it.promptBoundary() {
		p.prompts = p.promptHead.push(p.prompts, p.first+i)
	}
}

// cut retires the offsets in the suffix before any can be reused.
func (p *itemPositions) cut(i int) {
	n, _ := slices.BinarySearch(p.prompts, p.first+i)
	p.prompts = p.prompts[:n]
	p.edits = new(itemEdits)
}

func (it *Item) promptBoundary() bool { return it.Kind == KindUser || it.Kind == KindFinish }

// PromptAt finds the current run's prompt at or before i without scanning past
// the tool calls and answers of a long turn on each streaming frame.
func (s *State) PromptAt(i int) *Item {
	if i < 0 || i >= len(s.Items) {
		return nil
	}
	n, _ := slices.BinarySearch(s.index.prompts, s.ItemOffset(i)+1)
	if n == 0 {
		return nil
	}
	it := &s.Items[s.index.prompts[n-1]-s.index.first]
	if it.Kind != KindUser {
		return nil
	}

	return it
}

// frontSpace is the unused prefix of a slice. Both ends can grow:
// older pages use this prefix, live events append at the other end.
// The reducer owns both slices and only exposes the populated rows.
type frontSpace[T any] []T

func (head *frontSpace[T]) prepend(rows, earlier []T, more bool) []T {
	n := len(earlier)
	if n == 0 {
		if !more {
			*head = nil
		}

		return rows
	}
	if len(*head) < n {
		// Grow geometrically while there are more pages to read.
		// Leave room for live appends without another immediate copy.
		spare := 0
		if more {
			spare = max(n, len(rows)/2)
		}
		size := spare + n + len(rows)
		all := make([]T, size, size+max(8, len(rows)/16))
		copy(all[spare+n:], rows)
		*head = all[:spare+n]
	}
	start := len(*head) - n
	out := (*head)[start : len(*head)+len(rows)]
	copy(out, earlier)
	*head = (*head)[:start]
	if start == 0 || !more {
		*head = nil
	}

	return out
}

// release clears the first n rows and gives them back to the unused
// prefix. The caller has already moved anything it keeps from them.
func (head *frontSpace[T]) release(rows []T, n int) []T {
	clear(rows[:n])
	if *head == nil {
		*head = rows[:n]
	} else {
		*head = (*head)[:len(*head)+n]
	}

	return rows[n:]
}

func (head *frontSpace[T]) push(rows []T, next T) []T {
	n := len(*head)
	if n == 0 || len(rows) < cap(rows) {
		return append(rows, next)
	}
	// A growing append must carry the unused prefix with it.
	all := (*head)[:n+len(rows)]
	all = append(all, next)
	*head = all[:n]

	return all[n:]
}

func (s *State) resetItems() {
	s.Items, s.itemHead, s.index = nil, nil, itemPositions{}
	s.archive = historyArchive{}
	s.runningShells = 0
	s.agentIDs, s.agentHead, s.streaming = nil, nil, nil
	s.TranscriptGen++
	s.pressed, s.waiting, s.unlinked, s.Peek = nil, nil, nil, nil
	s.Selection, s.click = nil, clicks{}
}

// ItemOffset is an item's position relative to the original page. Unlike
// a slice index it remains stable when history is prepended.
func (s *State) ItemOffset(i int) int { return s.index.first + i }

// A short journal lets each renderer observe edits to distant rows
// without copying the transcript. Consecutive deltas to one item share
// one slot. Appends and prepends need no entries, as offsets stay stable.
type itemEdits struct {
	last, dropped int
	recent        [64]struct{ revision, offset int }
}

// ItemCursor is a renderer's last observation of a transcript's edits.
type ItemCursor struct {
	log      *itemEdits
	revision int
}

// ActivityVersion counts transcript edits without late presentation
// changes, such as a file link resolving or an image becoming visible.
func (it *Item) ActivityVersion() int { return it.Version - it.redraws }

// HeightVersion changes when the item's activity does or when its run's
// fold hides or shows it: a redraw alone, such as resolved file links,
// keeps the item's height.
func (it *Item) HeightVersion() int { return it.ActivityVersion() + it.refolds }

// redrawn invalidates the item's styling without reporting new output.
func (s *State) redrawn(i int) {
	s.Items[i].redraws++
	s.edited(i)
}

// edited advances both the per-item version and the change journal.
// Call it after direct changes to an existing row, as update does.
func (s *State) edited(i int) {
	s.Items[i].Version++
	s.noteRewindRow(&s.Items[i])
	log := s.index.edits
	if log == nil {
		return // directly supplied items have no journal
	}
	offset := s.ItemOffset(i)
	last := log.recent[log.last]
	if last.revision > 0 && last.offset != offset {
		log.last = (log.last + 1) % len(log.recent)
		log.dropped = log.recent[log.last].revision
	}
	log.recent[log.last].revision = last.revision + 1
	log.recent[log.last].offset = offset
}

// ItemEdits visits edits affecting layout or activity since the previous
// read, newest first. A replacement invalidates even the styled lines, since
// keys and versions can recur. A missed edit invalidates only aggregates.
// The cursor advances in either case so each renderer can resume tracking.
func (s *State) ItemEdits(cursor *ItemCursor, visit func(offset int)) (replaced, complete bool) {
	log := s.index.edits
	before := *cursor
	*cursor = ItemCursor{log: log}
	if log != nil {
		cursor.revision = log.recent[log.last].revision
	}
	if before.log != log {
		return true, false
	}
	if log == nil || before.revision < log.dropped {
		return false, false
	}
	for n := range len(log.recent) {
		edit := log.recent[(log.last-n+len(log.recent))%len(log.recent)]
		if edit.revision <= before.revision {
			break
		}
		visit(edit.offset)
	}

	return false, true
}
