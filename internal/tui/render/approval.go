package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/tui/state"
)

// approvalLines is the approval above the composer, after Codex's, in the
// panel the agent's questions share: the question in the frame, in the
// warning color, the model's reason, the command, and the choices with
// their keys.
func (st *Styles) approvalLines(a state.Approval, w int) []string {
	if a.ComputerUse {
		return st.computerApproval(a, w)
	}
	return st.commandApproval(a, w, true)
}

func (st *Styles) commandApproval(a state.Approval, w int, choices bool) []string {
	title := "Run this command?"
	switch {
	case a.MCPTool != "":
		title = "Call this MCP tool?"
	case a.Escalation:
		title = "Run outside the sandbox?"
	}
	inner := max(w-4, 1)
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
	if !choices {
		return st.panel(title, st.warn.Bold(true), body, "n decline", w)
	}
	if a.Answered {
		return st.panel(title, st.warn.Bold(true), body, "answering…", w)
	}
	keys, labels := []string{"y"}, []string{"Yes, proceed"}
	answers := []approval.Answer{approval.Approve}
	hint := "y yes"
	if len(a.Prefix) > 0 {
		keys, labels = append(keys, "s"), append(labels, "Yes, and don't ask again for commands that start with `"+approvalLabel(strings.Join(a.Prefix, " "))+"`")
		hint += " · s always for the prefix"
		answers = append(answers, approval.ApprovePrefix)
	}
	if a.MCPTool != "" {
		// Codex's MCP prompt says "Allow and don't ask me again".
		keys, labels = append(keys, "a"), append(labels, "Yes, and don't ask again for this tool")
		hint += " · a always for the tool"
		answers = append(answers, approval.ApproveTool)
	}
	if a.GrantRoot != "" {
		keys, labels = append(keys, "w"), append(labels, "Yes, and allow writes to "+approvalLabel(a.GrantRoot)+" for this session")
		hint += " · w allow the directory"
		answers = append(answers, approval.ApproveGrant)
	}
	selected := slices.Index(answers, a.Selected)
	if a.Confirm {
		hint = "Select, then Enter"
		if selected >= 0 {
			hint = "Enter to confirm"
		}
	}
	keys, labels = append(keys, "n"), append(labels, "No, and tell the agent what to do differently")
	// Leave room for the selection marker, shortcut and spaces. Keep
	// the scope visible even when the confirmation hint replaces the
	// shortcuts. A compact grant names its target on separate rows.
	body = append(body, compactChoices(a, inner, keys, labels, append(answers, approval.Decline))...)
	body = append(body, "")
	body = append(body, st.choiceRows(keys, labels, make([]string, len(keys)), selected, inner)...)

	return st.panel(title, st.warn.Bold(true), body, hint+" · n or esc no", w)
}

const alwaysLabel = "Always"

func compactChoices(a state.Approval, inner int, keys, labels []string, answers []approval.Answer) []string {
	var targets []string
	for i, answer := range answers {
		if ansi.StringWidth(labels[i])+4 <= inner {
			continue
		}
		var title, value string
		switch answer {
		case approval.ApprovePrefix:
			labels[i], title, value = alwaysLabel, "Prefix", strings.Join(a.Prefix, " ")
		case approval.ApproveTool:
			labels[i], title, value = alwaysLabel, "Tool", a.MCPTool
		case approval.ApproveGrant:
			labels[i], title, value = "Session", "Writes to", a.GrantRoot
		case approval.Approve:
			labels[i] = "Once"
		case approval.Decline:
			labels[i] = "Decline"
		}
		if title != "" {
			header := keys[i] + " " + title + ":"
			value = approvalLabel(value)
			if ansi.StringWidth(header+" "+value) <= inner {
				targets = append(targets, header+" "+value)
			} else {
				targets = append(targets, header)
				targets = append(targets, strings.Split(ansi.Hardwrap(value, inner, true), "\n")...)
			}
		}
	}

	return targets
}

// Keep each choice on one physical row without turning embedded
// newlines in an argument or directory name into ordinary spaces.
func approvalLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`).Replace(s)
}

func (st *Styles) computerApproval(a state.Approval, w int) []string {
	return st.computerPage(a, w, 0, 0).lines
}

type approvalPage struct {
	lines []string
	last  int
}

func (st *Styles) computerPage(a state.Approval, w, h, page int) approvalPage {
	const title = "Allow computer use?"
	inner := max(w-4, 1)
	var body []string
	if id := a.ComputerAccess.ID; id != "" {
		for line := range strings.SplitSeq(ansi.Hardwrap("App: "+id, inner, true), "\n") {
			body = append(body, st.bold.Render(line))
		}
	}
	// Reserve the frame, spacer and all choices on every page. Never
	// reflow the text when enabling approval on the final page.
	keys, labels, selected := computerChoices(a, inner)
	available := h - 3 - len(keys) - len(body)
	lines := strings.Split(ansi.Hardwrap(a.Command, inner, true), "\n")
	why := strings.Split(ansi.Hardwrap(ansi.Wordwrap(oneLine(a.Justification), inner, ""), inner, true), "\n")
	last := 0
	if h > 0 && len(lines)+len(why) > available {
		if available < 3 || w < panelMin {
			last = -1
		} else {
			// Leave room for a page counter and navigation hint.
			available--
			last = (len(lines) + len(why) - 1) / available
			page = min(max(page, 0), last)
			body = append(body, st.dim.Render(fmt.Sprintf("%d/%d · PgUp/PgDn", page+1, last+1)))
		}
	}
	start, end := 0, len(lines)+len(why)
	if last > 0 {
		start = page * available
		end = min(start+available, end)
	} else if last < 0 {
		end = min(end, max(h, 0))
	}
	for i := start; i < end; i++ {
		if i < len(lines) {
			body = append(body, st.bold.Render(lines[i]))
		} else {
			body = append(body, st.italic.Render(why[i-len(lines)]))
		}
	}
	if last < 0 || page < last || w < panelMin {
		return approvalPage{st.panel(title, st.warn.Bold(true), body, "PgDn · n decline", w), last}
	}
	if a.Answered {
		return approvalPage{st.panel(title, st.warn.Bold(true), body, "answering…", w), last}
	}
	hint := "Select, then Enter"
	if inner < 20 {
		hint = "Choose"
	}
	if selected >= 0 {
		hint = "Enter to confirm"
	}
	body = append(body, "")
	body = append(body, st.choiceRows(keys, labels, make([]string, len(keys)), selected, inner)...)

	return approvalPage{st.panel(title, st.warn.Bold(true), body, hint+" · n or esc decline", w), last}
}

func computerChoices(a state.Approval, inner int) ([]string, []string, int) {
	once, session, always := "Allow once", "Allow for this session", "Allow for all sessions"
	if inner < 4+len(always) {
		once, session, always = "Once", "Session", alwaysLabel
	}
	selected := -1
	var keys, labels []string
	add := func(key, label string, scope approval.Answer) {
		if a.Selected == scope {
			selected = len(keys)
		}
		keys = append(keys, key)
		labels = append(labels, label)
	}
	add("y", once, approval.Approve)
	if a.ComputerAccess.Session {
		add("s", session, approval.ApproveAppSession)
	}
	if a.ComputerAccess.Always {
		add("a", always, approval.ApproveAppAlways)
	}
	add("n", "Decline", approval.Decline)

	return keys, labels, selected
}

// LastComputerPage is the first page where approval is allowed, or -1
// if the terminal cannot show the target and controls together.
func (c *Cache) LastComputerPage(a state.Approval, w, h int) int {
	if w < panelMin || h < 1 {
		return -1
	}
	return c.styles.computerPage(a, w, h, 0).last
}

// ApprovalFits reports whether the prompt can be reviewed without losing
// its command or controls to vertical clipping.
func (c *Cache) ApprovalFits(a state.Approval, w, h int) bool {
	if w < panelMin || h < 1 {
		return false
	}
	if a.ComputerUse {
		return c.LastComputerPage(a, w, h) >= 0
	}

	return len(c.styles.approvalLines(a, w)) <= h
}

// A short terminal gives up the composer and transcript before any part
// of the action. If even that isn't enough, show the target and wait.
func (c *Cache) approvalScreen(s state.State, above int, f Frame) (string, bool) {
	a, ok := s.PendingApproval()
	if !ok {
		return "", false
	}
	var p approvalPage
	if a.ComputerUse {
		p = c.styles.computerPage(a, f.Width, f.Height, f.ApprovalPage)
	} else {
		p.lines = c.styles.approvalLines(a, f.Width)
	}
	panel := p.lines
	// Reserve the draft, its two band rows, a blank and the footer.
	below := strings.Count(f.Composer, "\n") + 1 + 4
	if p.last == 0 && f.Width >= panelMin && above+len(panel)+below <= f.Height {
		return "", false
	}
	if p.last < 0 || f.Width < panelMin || len(panel) > f.Height {
		if !a.ComputerUse {
			panel = c.styles.commandApproval(a, f.Width, false)
		}
		prompt := ansi.Truncate("Enlarge to review · n to decline", f.Width, "…")
		panel = append([]string{prompt}, panel[:min(len(panel), f.Height-1)]...)
	}

	return strings.Join(panel, "\n"), true
}
