package render

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// A warning stays on the header even when the first worktree was kept.
func (st *Styles) noticeSummary(g *state.ToolGroup, w int) []string {
	arrow := "▸ "
	if g.Expanded {
		arrow = "▾ "
	}
	if !g.Notices.Grants {
		label := updateSummary(g, w-4)

		return []string{st.dim.Render(ansi.Truncate("  "+arrow+label, w, "…"))}
	}
	n := g.Notices.NotRestored
	if n == 0 {
		label := fmt.Sprintf("%d worktree write grants kept", g.Count)
		if ansi.StringWidth(label) > w-4 {
			label = fmt.Sprintf("%d grants kept", g.Count)
		}

		return []string{st.dim.Render(ansi.Truncate("  "+arrow+label, w, "…"))}
	}
	kept := ""
	if g.Count > n {
		kept = fmt.Sprintf(" · %d kept", g.Count-n)
	}
	prefix := "  ! " + arrow
	label := fmt.Sprintf("Worktree write grants · %d not restored", n)
	if w <= 48 || ansi.StringWidth(prefix+label+kept) > w {
		label = fmt.Sprintf("%d grants not restored", n)
	}
	if ansi.StringWidth(prefix+label+kept) > w {
		label = fmt.Sprintf("%d not restored", n)
	}
	header := st.warn.Render(prefix+label) + st.dim.Render(kept)
	out := []string{ansi.Truncate(header, w, "…")}
	if !g.Expanded && len(g.Notices.Names) > 0 {
		out = append(out, st.dim.Render(affectedNames(g.Notices, w)))
	}

	return out
}

func affectedNames(summary *state.NoticeSummary, w int) string {
	more := ""
	if n := summary.NotRestored - len(summary.Names); n > 0 {
		more = fmt.Sprintf(" +%d", n)
	}
	names := summary.Names
	line := "      " + strings.Join(names, ", ") + more
	if ansi.StringWidth(line) <= w {
		return line
	}
	// Leave both names visible when the first is long.
	budget := max(1, (w-6-len(more)-2*(len(names)-1))/len(names))
	var parts []string
	for _, name := range names {
		// Similar branch names often differ only at the end.
		if width := ansi.StringWidth(name); width > budget {
			name = ansi.TruncateLeft(name, width-budget+1, "…")
		}
		parts = append(parts, name)
	}

	return ansi.Truncate("      "+strings.Join(parts, ", ")+more, w, "…")
}

func updateSummary(g *state.ToolGroup, w int) string {
	base := fmt.Sprintf("%d context updates", g.Count)
	if n := g.Notices.ConfigSaves; n > 0 {
		base = fmt.Sprintf("%d config changes", n)
	}
	var topics []string
	permissions := false
	for _, topic := range g.Counts {
		label := topic.Label
		permissions = permissions || label == "permissions"
		if topic.Done > 1 {
			label += fmt.Sprintf(" ×%d", topic.Done)
		}
		topics = append(topics, label)
	}
	full := base + " · " + strings.Join(topics, ", ")
	if ansi.StringWidth(full) <= w {
		return full
	}
	if permissions {
		if ansi.StringWidth(base+" · permissions included") <= w {
			return base + " · permissions included"
		}
		return fmt.Sprintf("%d updates · permissions", g.Count)
	}

	return base
}
