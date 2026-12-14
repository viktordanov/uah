package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/tui/state"
)

// approvalLines is the approval above the composer, after Codex's, in the
// panel the agent's questions share: the question in the frame, in the
// warning color, the model's reason, the command, and the choices with
// their keys.
func (st *Styles) approvalLines(a state.Approval, w int) []string {
	title := "Run this command?"
	switch {
	case a.ComputerUse:
		return st.computerApproval(a, w)
	case a.MCPTool != "":
		title = "Call this MCP tool?"
	case a.Escalation:
		title = "Run outside the sandbox?"
	}
	inner := max(w-4, panelMin)
	var body []string
	if a.Justification != "" {
		body = append(body, st.italic.Render("Reason: "+oneLine(a.Justification)))
	}
	for line := range strings.SplitSeq(strings.TrimRight(a.Command, "\n"), "\n") {
		body = append(body, st.bold.Render("$ "+line))
		if len(body) > 8 {
			body = append(body, st.dim.Render("…"))

			break
		}
	}
	if a.Answered {
		return st.panel(title, st.warn.Bold(true), body, "answering…", w)
	}
	keys, labels := []string{"y"}, []string{"Yes, proceed"}
	hint := "y yes"
	if len(a.Prefix) > 0 {
		keys, labels = append(keys, "s"), append(labels, "Yes, and don't ask again for commands that start with `"+strings.Join(a.Prefix, " ")+"`")
		hint += " · s always for the prefix"
	}
	if a.MCPTool != "" {
		// Codex's MCP prompt says "Allow and don't ask me again".
		keys, labels = append(keys, "a"), append(labels, "Yes, and don't ask again for this tool")
		hint += " · a always for the tool"
	}
	if a.GrantRoot != "" {
		keys, labels = append(keys, "w"), append(labels, "Yes, and allow writes to "+a.GrantRoot+" for this session")
		hint += " · w allow the directory"
	}
	keys, labels = append(keys, "n"), append(labels, "No, and tell the agent what to do differently")
	body = append(body, "")
	body = append(body, st.choiceRows(keys, labels, make([]string, len(keys)), -1, inner)...)

	return st.panel(title, st.warn.Bold(true), body, hint+" · n or esc no", w)
}

func (st *Styles) computerApproval(a state.Approval, w int) []string {
	const title = "Allow computer use?"
	inner := max(w-4, 1)
	command := a.Command
	if id := a.ComputerAccess.ID; id != "" {
		command = "App: " + id + "\n" + command
	}
	var body []string
	for line := range strings.SplitSeq(ansi.Hardwrap(command, inner, true), "\n") {
		body = append(body, st.bold.Render(line))
	}
	for line := range strings.SplitSeq(ansi.Hardwrap(ansi.Wordwrap(oneLine(a.Justification), inner, ""), inner, true), "\n") {
		body = append(body, st.italic.Render(line))
	}
	if a.Answered {
		return st.panel(title, st.warn.Bold(true), body, "answering…", w)
	}
	once, session, always := "Allow once", "Allow for this session", "Allow for all sessions"
	// choiceRows reserves two cells for indentation and two for the key.
	// Keep every scope distinct even at the minimum panel width.
	if inner < 4+len(always) {
		once, session, always = "Once", "Session", "Always"
	}
	keys, labels := []string{"y"}, []string{once}
	hint := "y once"
	if a.ComputerAccess.Session {
		keys, labels = append(keys, "s"), append(labels, session)
		hint += " · s session"
	}
	if a.ComputerAccess.Always {
		keys, labels = append(keys, "a"), append(labels, always)
		hint += " · a always"
	}
	keys, labels = append(keys, "n"), append(labels, "Decline")
	body = append(body, "")
	body = append(body, st.choiceRows(keys, labels, make([]string, len(keys)), -1, inner)...)

	return st.panel(title, st.warn.Bold(true), body, hint+" · n or esc decline", w)
}

// ComputerApprovalFits also guards the approval keys. Never show just the
// tail of an action with an active "allow" choice below it.
func (c *Cache) ComputerApprovalFits(a state.Approval, w, h int) bool {
	return w >= panelMin && len(c.styles.computerApproval(a, w)) <= h
}

// A short terminal gives up the composer and transcript before any part
// of the action. If even that isn't enough, show the target and wait.
func computerApprovalScreen(s state.State, panel []string, above int, f Frame) (string, bool) {
	if a, ok := s.PendingApproval(); !ok || !a.ComputerUse {
		return "", false
	}
	// Reserve the draft, its two band rows, a blank and the footer.
	below := strings.Count(f.Composer, "\n") + 1 + 4
	if f.Width >= panelMin && above+len(panel)+below <= f.Height {
		return "", false
	}
	if f.Width < panelMin || len(panel) > f.Height {
		prompt := ansi.Truncate("Enlarge to review · n to decline", f.Width, "…")
		panel = append([]string{prompt}, panel[:min(len(panel), f.Height-1)]...)
	}

	return strings.Join(panel, "\n"), true
}
