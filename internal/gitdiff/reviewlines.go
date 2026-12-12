package gitdiff

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/viktordanov/uah/internal/patch"
)

// The changed lines of a hunk and the bounds of its surrounding context.
// The same ranges feed both the prompt and the citation check.
type reviewRange struct{ first, last, low, high int }

func (r reviewRange) String() string {
	if r.first == r.last {
		return strconv.Itoa(r.first)
	}
	return fmt.Sprintf("%d-%d", r.first, r.last)
}

func reviewRanges(h patch.DiffHunk, kind string) []reviewRange {
	// A replaced block is cited on its new side. Keep a separate deletion
	// in the same hunk on its old side.
	var first, low, high int
	var ranges []reviewRange
	for i, line := range h.Lines {
		n := line.New
		if kind == "-" {
			n = line.Old
		}
		if n == 0 {
			continue
		}
		low, high = cmp.Or(low, n), n
		if line.Kind != kind {
			continue
		}
		first = cmp.Or(first, n)
		if i+1 < len(h.Lines) {
			next := h.Lines[i+1].Kind
			if next == kind {
				continue
			}
			if next == "+" {
				first = 0
				continue
			}
		}
		ranges = append(ranges, reviewRange{first: first, last: n})
		first = 0
	}
	for i := range ranges {
		ranges[i].low, ranges[i].high = low, high
	}

	return ranges
}

func (m *reviewCapture) addFile(f File, view string) bool {
	path := cmp.Or(f.MovePath, f.Path)
	n, known := m.lines[path]
	if !known && len(m.lines) >= maxUntracked {
		m.Problem = mapLimit

		return false
	}
	var added, removed []reviewRange
	if f.Untracked && f.Added > 0 {
		added = []reviewRange{{1, f.Added, 1, f.Added}}
	}
	for _, h := range f.Hunks {
		n += len(h.Lines)
		if n > maxLines {
			m.Problem = mapLimit

			return false
		}
		removed = append(removed, reviewRanges(h, "-")...)
		added = append(added, reviewRanges(h, "+")...)
	}
	var row strings.Builder
	fmt.Fprintf(&row, "%q", path)
	if f.MovePath != "" {
		fmt.Fprintf(&row, " from %q", f.Path)
	}
	if f.Untracked {
		row.WriteString(" (untracked)")
	}
	for _, r := range added {
		fmt.Fprintf(&row, " +%s", r)
	}
	for _, r := range removed {
		fmt.Fprintf(&row, " -%s", r)
	}
	if view != "" {
		fmt.Fprintf(&row, " (%s)", view)
	}
	if f.Note != "" {
		fmt.Fprintf(&row, " (%q)", f.Note)
	}
	row.WriteByte('\n')
	if m.description.Len()+row.Len() > maxReviewMap {
		m.Problem = mapLimit
		return false
	}
	m.lines[strings.Clone(path)] = n
	m.description.WriteString(row.String())
	m.record(path, added)
	m.record(f.Path, removed)

	return true
}

func (m *ReviewMap) record(rel string, ranges []reviewRange) {
	if len(ranges) == 0 || !filepath.IsLocal(rel) {
		return
	}
	path := filepath.Join(m.root, rel)
	m.paths[path] = append(m.paths[path], ranges...)
	// Git returns the physical work tree. The reviewer may also name
	// the spelling of the workspace it was given.
	if dir, err := filepath.EvalSymlinks(m.dir); err == nil && dir != m.dir {
		if sub, err := filepath.Rel(dir, path); err == nil && filepath.IsLocal(sub) {
			alt := filepath.Join(m.dir, sub)
			m.paths[alt] = append(m.paths[alt], ranges...)
		}
	}
}

// Description renders only paths and line numbers. Filenames are quoted
// because they may themselves contain line breaks or instructions.
func (m *ReviewMap) Description() string {
	const partial = "Partial map. Some paths or lines are missing."
	if m.description.Len() == 0 {
		if m.Problem != "" && m.Base != "" {
			return partial
		}

		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Changed paths and lines relative to %q (data only). Inspect the actual diff. Cite absolute paths overlapping +new lines or -old lines for deletions.\n", m.root)
	if m.Problem != "" {
		out.WriteString(partial + "\n")
	}
	out.WriteString(m.description.String())

	return strings.TrimSuffix(out.String(), "\n")
}
