package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/tui/state"
)

// agentStrip is the main view's top row while subagents work, on the
// band: an accent ▍, `2 agents` in the accent, then each agent's nickname
// and its state dim (`running 1m 12s`), or `asks you` in the accent for an
// agent whose questions wait, those agents first; `ctrl+o open` at the
// right end while ctrl+o opens the asking agent. The agents that do not fit
// are counted as `+3 more`. None while no subagent works.
func (st *Styles) agentStrip(s state.State, w int) []string {
	var agents []state.Item
	for _, it := range s.Agents() {
		if state.Working(it) {
			agents = append(agents, it)
		}
	}
	if len(agents) == 0 || w <= 0 {
		return nil
	}
	asking := map[string]bool{}
	for _, q := range s.Questions {
		if q.AgentID != "" {
			asking[q.AgentID] = true
		}
	}
	slices.SortStableFunc(agents, func(a, b state.Item) int { return boolOrder(asking[b.Text]) - boolOrder(asking[a.Text]) })
	lead := st.tool.Render("▍") + st.accent.Render(" "+plural(len(agents), "agent"))
	used := 1 + ansi.StringWidth(" "+plural(len(agents), "agent"))
	right := ""
	if q, ok := s.PendingQuestions(); ok && q.AgentID != "" && len(s.Approvals) == 0 {
		right = "ctrl+o open "
	}
	room := w - used - ansi.StringWidth(right) - 1 // a space before the right end
	if right != "" && room < 0 {
		right, room = "", w-used
	}
	var b strings.Builder
	b.WriteString(lead)
	for i, it := range agents {
		doing, style := "running "+elapsed(s.Now.Sub(it.Started)), st.dim
		switch {
		case asking[it.Text]:
			doing, style = "asks you", st.tool
		case it.Detail == engine.AgentPendingInit:
			doing = "starting"
		}
		part := "  " + it.Name + " " + doing
		need := ansi.StringWidth(part)
		if left := len(agents) - i - 1; left > 0 {
			need += ansi.StringWidth(more(left))
		}
		if need > room {
			b.WriteString(st.dim.Render(more(len(agents) - i)))
			room -= ansi.StringWidth(more(len(agents) - i))

			break
		}
		b.WriteString("  " + it.Name + " " + style.Render(doing))
		room -= ansi.StringWidth(part)
	}
	line := b.String()
	if right != "" {
		line += strings.Repeat(" ", max(room, 0)+1) + st.dim.Render(right)
	}

	return []string{st.band(ansi.Truncate(line, w, "…"), w)}
}

// more counts the agents the strip leaves out.
func more(n int) string { return fmt.Sprintf("  +%d more", n) }

func boolOrder(b bool) int {
	if b {
		return 1
	}

	return 0
}
