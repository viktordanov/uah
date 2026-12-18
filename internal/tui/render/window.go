package render

import (
	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// A window is addressed by item and row, never by laying out all later
// items. Item -1 is the banner and -2 is past either end. drawn lasts
// one frame so the two walks over the visible rows share even live lines.
type rowPoint struct{ item, line int }

// Keep small transcripts and the last few scroll steps exact. A wheel
// step near the bottom can then follow the tail as soon as it reaches it.
const exactTailItems = 64

type viewport struct {
	s             *state.State
	c             *Cache
	w, h          int
	bannerVersion *string // nil when this transcript has no banner
	drawn         map[int][]string
	pastTop       int
	pastBottom    int
	gap           bool
	coldTop       bool
	exact         int // walk a whole key step even if the composer leaves few transcript rows
}

func (v *viewport) lines(i int) []string {
	if lines, ok := v.drawn[i]; ok {
		return lines
	}
	var lines []string
	if i >= 0 {
		lines = v.c.transcriptLines(v.s, i, v.w)
	} else if v.bannerVersion != nil {
		// Draw the banner only when the window reaches it.
		lines = v.c.styles.banner(*v.s, *v.bannerVersion, v.w)
		// One blank line between the banner and the first item.
		if p := v.seek(0, 1); p.item >= 0 && v.lines(p.item)[0] == "" {
			lines = lines[:len(lines)-1]
		}
	}
	v.drawn[i] = lines

	return lines
}

// seek finds the first visible row from item i in the given direction.
func (v *viewport) seek(i, dir int) rowPoint {
	v.gap = false
	for ; i >= -1 && i < len(v.s.Items); i += dir {
		if i >= 0 {
			if v.s.Items[i].Kind == state.KindHistoryPage {
				v.gap = true
				return rowPoint{item: -2}
			}
			if dir < 0 {
				i = groupStart(v.s, i)
			} else if end := foldEnd(v.s, i); end != i {
				i = end
				continue
			} else if g := v.s.ToolGroup(&v.s.Items[i]); g != nil && !g.Expanded && g.First != v.s.Items[i].Key {
				i = v.s.Order(g.Last)
				continue
			}
		}
		n := len(v.lines(i))
		if n > 0 {
			if dir > 0 {
				return rowPoint{i, 0}
			}

			return rowPoint{i, n - 1}
		}
	}

	return rowPoint{item: -2}
}

// move walks actual rows, clamping at either edge.
func (v *viewport) move(p rowPoint, n int) rowPoint {
	if p.item == -2 && n < 0 {
		v.pastTop -= n // no visible rows
	}
	for p.item >= -1 && n != 0 {
		dir, left := 1, len(v.lines(p.item))-p.line-1
		if n < 0 {
			dir, left = -1, p.line
		}
		if n*dir <= left {
			p.line += n

			return p
		}
		p.line += left * dir
		next := v.seek(p.item+dir, dir)
		if next.item == -2 {
			if dir < 0 {
				// Include any excess while locating the endpoint as well
				// as while filling the window above it.
				v.pastTop += -n - left
				v.coldTop = v.gap
			} else if v.gap {
				v.pastBottom += n - left
			}

			return p
		}
		p = next
		n -= (left + 1) * dir
	}

	return p
}

// End jumps, focused items and pinned bottom rows need no estimates. For
// a distant absolute scroll, skip whole items by height and lay out only
// the last few screenfuls. Keep short transcripts exact.
func (v *viewport) endpoint() rowPoint {
	if key := focusKey(*v.s); key != "" {
		if i := v.s.Order(key); i >= 0 && len(v.lines(i)) > 0 {
			room := v.h - min(v.h/3, max(v.h-len(v.lines(i)), 0))

			return v.move(rowPoint{item: i}, room-1)
		}
	}
	at, delta := v.s.ScrollStart()
	// A negative delta always walks down from the anchor. Only an
	// upward jump can be absolute. End uses ScrollToBottom directly.
	if at.Key != "" && v.s.Pinned() && (delta <= v.exact || v.s.HasColdHistory()) {
		if i := v.s.Order(at.Key); i >= -1 {
			p := v.seek(i, -1)
			switch p.item {
			case i:
				base := firstPosition(at.Key, v.lines(i))
				p.line = min(max(0, at.Line-base), p.line)
			case -2:
				p = v.seek(-1, 1)
			}

			end := v.move(p, -delta)
			if r := v.s.Order(v.s.Reveal()); r >= 0 {
				// An opened group past the bottom scrolls into view, as
				// far as its header on the second row: the first may hold
				// the pinned prompt.
				if last := v.seek(r, -1); last.item >= 0 && after(last, end) {
					end = earliest(last, v.move(p, max(0, v.h-2)))
				}
			}

			return end
		}
	}

	return v.absoluteEnd()
}

func (v *viewport) absoluteEnd() rowPoint {
	i, remaining := len(v.s.Items)-1, v.s.Scroll
	if len(v.s.Items) > exactTailItems && remaining > v.exact && !v.s.HasColdHistory() {
		for ; i >= 0 && remaining > 2*v.h; i-- {
			n := v.height(i)
			if n > remaining {
				break
			}
			remaining -= n
		}
		if i < 0 {
			return v.seek(-1, 1)
		}
	}

	return v.move(v.seek(i, -1), -remaining)
}

// after reports whether a comes after b in the transcript.
func after(a, b rowPoint) bool {
	return a.item > b.item || (a.item == b.item && a.line > b.line)
}

// earliest is the first of two points.
func earliest(a, b rowPoint) rowPoint {
	if after(a, b) {
		return b
	}

	return a
}

func (v *viewport) below(p rowPoint) int {
	v.c.anchorTail = state.TailVersion{}
	if p.item == -2 {
		return 0
	}
	rows := len(v.lines(p.item)) - 1 - p.line
	// The row count can shrink when a live item changes from measured
	// to estimated. Keep the same activity counters on both sides.
	var tail tailSum
	if len(v.s.Items)-p.item-1 <= exactTailItems {
		for i := p.item + 1; i < len(v.s.Items); i++ {
			tail.include(v.s, &v.s.Items[i], v.exactHeight(i))
		}
	} else {
		tail = v.tailBelow(p.item + 1)
	}
	v.c.anchorTail = state.TailVersion{
		Items:       tail.items + 1, // include the anchor (or banner)
		Versions:    tail.versions,
		Output:      tail.output,
		Completions: tail.completions,
		AnchorRows:  rows,
	}
	if p.item >= 0 {
		v.c.anchorTail.AnchorVersion = v.s.Items[p.item].ActivityVersion()
	}

	return rows + tail.rows
}

func (v *viewport) atTop(p rowPoint) bool {
	if p.item == -2 {
		return true
	}
	if p.line != 0 {
		return false
	}

	return p.item == -1 || (v.bannerVersion == nil && v.seek(p.item-1, -1).item == -2)
}

// transcript returns exactly height lines and remembers the source row
// of each. Walking back from the target and then forward also fills a
// window whose target was too close to the beginning.
func transcript(s state.State, c *Cache, frame Frame, height int) []string {
	w := frame.Width
	v := viewport{s: &s, c: c, w: w, h: height, drawn: make(map[int][]string), exact: max(4*height, frame.Height)}
	if !s.Details && s.SessionID != "" && s.OlderRuns == 0 {
		v.bannerVersion = &frame.Version
	}
	first := v.move(v.endpoint(), 1-height)
	out := make([]string, 0, height)
	refs := make([]state.TextPos, 0, height)
	last := first
	from, selected := 0, 0
	for p := first; p.item >= -1 && len(out) < height; {
		key := state.BannerKey
		if p.item >= 0 {
			key = s.Items[p.item].Key
		}
		lines := v.lines(p.item)
		base := firstPosition(key, lines)
		for ; p.line < len(lines) && len(out) < height; p.line++ {
			if s.Backtrack != nil && key == s.Backtrack.Key {
				if selected == 0 {
					from = len(out)
				}
				selected++
			}
			out = append(out, ansi.Truncate(lines[p.line], w, ""))
			refs = append(refs, state.TextPos{Key: key, Line: base + p.line})
			last = p
		}
		if len(out) == height {
			break
		}
		p = v.seek(p.item+1, 1)
	}
	if s.Find != nil {
		c.styles.fade(out, 0, 0)
	} else if s.Backtrack != nil {
		c.styles.fade(out, from, selected)
	}
	c.scrolled, c.bottom = v.below(last), state.TextPos{}
	c.maxScroll, c.pastTop, c.pastBottom, c.first = -1, 0, v.pastBottom, ""
	c.coldTop = v.coldTop
	if v.atTop(first) || v.coldTop {
		c.maxScroll, c.pastTop = c.scrolled, v.pastTop
	}
	if len(refs) > 0 {
		c.first = refs[0].Key
		c.bottom = refs[len(refs)-1]
	}
	if pad := height - len(out); pad > 0 {
		out = append(make([]string, pad, height), out...)
		refs = append(make([]state.TextPos, pad, height), refs...)
	} else if v.pinPrompt(first, out) {
		// The pin replaces a row, not a row's identity. Leave it out of
		// selection, links, highlights and image placement just like padding.
		refs[0] = state.TextPos{}
	}
	c.selectWindow(s, out, refs)
	c.markMatches(s, out)
	c.notes(s, out, w)

	return out
}
