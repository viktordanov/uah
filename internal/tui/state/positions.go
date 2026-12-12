package state

// itemPositions stores offsets from the first row of the initial page.
// An earlier page gets negative offsets. Only the origin changes for
// existing rows, so no existing key needs reindexing at a page boundary.
type itemPositions struct {
	first int
	keys  map[string]int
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
	}
	p.keys[key] = p.first + i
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
	s.agentIDs, s.agentHead = nil, nil
}
