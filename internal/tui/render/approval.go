package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/tui/state"
)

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
		if ansi.StringWidth(labels[i])+4 <= inner && (answer != approval.ApproveTool || toolNameFits(a, inner)) {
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

// The full MCP choice says "this tool". Its name must survive both
// the shell prompt and the ellipsis when the arguments are clipped.
func toolNameFits(a state.Approval, inner int) bool {
	line, _, _ := strings.Cut(a.Command, "\n")
	visible := ansi.Truncate("$ "+untab(line), inner, "…")
	return strings.HasPrefix(visible, "$ "+a.MCPTool)
}

// Keep each choice on one physical row without turning embedded
// newlines in an argument or directory name into ordinary spaces.
func approvalLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
}

type computerLayoutKey struct {
	id, command, reason string
	access              approval.ComputerAccess
	width, height       int
}

type computerLayout struct {
	key             computerLayoutKey
	app, lines, why []string
	available, last int
}

// The action can be a whole document. Wrap it once for navigation, fit
// checks and redraws. Selection and confirmation affect only the controls.
func (c *Cache) computerPages(a state.Approval, w, h int) *computerLayout {
	key := computerLayoutKey{a.ID, a.Command, a.Justification, a.ComputerAccess, w, h}
	if c.computer != nil && c.computer.key == key {
		return c.computer
	}
	p := &computerLayout{key: key}
	inner := max(w-4, 1)
	if id := a.ComputerAccess.ID; id != "" {
		p.app = strings.Split(ansi.Hardwrap("App: "+id, inner, true), "\n")
	}
	// Reserve the frame, spacer and all choices on every page. Never
	// reflow the text when enabling approval on the final page.
	keys, _, _ := computerChoices(a, inner)
	p.available = h - 3 - len(keys) - len(p.app)
	p.lines = strings.Split(ansi.Hardwrap(a.Command, inner, true), "\n")
	p.why = strings.Split(ansi.Hardwrap(ansi.Wordwrap(oneLine(a.Justification), inner, ""), inner, true), "\n")
	if n := len(p.lines) + len(p.why); n > p.available {
		if p.available < 3 || w < panelMin {
			p.last = -1
		} else {
			// Leave room for a page counter and navigation hint.
			p.available--
			p.last = (n - 1) / p.available
		}
	}
	c.computer = p

	return p
}

func (st *Styles) computerPage(a state.Approval, p *computerLayout, page int) []string {
	const title = "Allow computer use?"
	w := p.key.width
	inner := max(w-4, 1)
	var body []string
	for _, line := range p.app {
		body = append(body, st.bold.Render(line))
	}
	start, end := 0, len(p.lines)+len(p.why)
	if p.last > 0 {
		page = min(max(page, 0), p.last)
		body = append(body, st.dim.Render(fmt.Sprintf("%d/%d · PgUp/PgDn", page+1, p.last+1)))
		start = page * p.available
		end = min(start+p.available, end)
	} else if p.last < 0 {
		end = min(end, p.key.height)
	}
	for i := start; i < end; i++ {
		if i < len(p.lines) {
			body = append(body, st.bold.Render(p.lines[i]))
		} else {
			body = append(body, st.italic.Render(p.why[i-len(p.lines)]))
		}
	}
	if p.last < 0 || page < p.last || w < panelMin {
		return st.panel(title, st.warn.Bold(true), body, "PgDn · n decline", w)
	}
	if a.Answered {
		return st.panel(title, st.warn.Bold(true), body, "answering…", w)
	}
	keys, labels, selected := computerChoices(a, inner)
	hint := "Select, then Enter"
	if inner < 20 {
		hint = "Choose"
	}
	if selected >= 0 {
		hint = "Enter to confirm"
	}
	body = append(body, "")
	body = append(body, st.choiceRows(keys, labels, make([]string, len(keys)), selected, inner)...)

	return st.panel(title, st.warn.Bold(true), body, hint+" · n or esc decline", w)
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
	return c.computerPages(a, w, h).last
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

	return len(c.styles.commandApproval(a, w, true)) <= h
}

// A short terminal gives up the composer and transcript before any part
// of the action. If even that isn't enough, show the target and wait.
func (c *Cache) approvalScreen(s state.State, above int, f Frame) ([]string, bool) {
	a, ok := s.PendingApproval()
	if !a.ComputerUse {
		c.computer = nil
	}
	if !ok {
		return nil, false
	}
	var panel []string
	var last int
	if a.ComputerUse {
		p := c.computerPages(a, f.Width, f.Height)
		panel, last = c.styles.computerPage(a, p, f.ApprovalPage), p.last
	} else {
		panel = c.styles.commandApproval(a, f.Width, true)
	}
	// Reserve the draft, its two band rows, a blank and the footer.
	below := strings.Count(f.Composer, "\n") + 1 + 4
	if last == 0 && f.Width >= panelMin && above+len(panel)+below <= f.Height {
		return panel, false
	}
	if last < 0 || f.Width < panelMin || len(panel) > f.Height {
		if !a.ComputerUse {
			panel = c.styles.commandApproval(a, f.Width, false)
		}
		prompt := ansi.Truncate("Enlarge to review · n to decline", f.Width, "…")
		panel = append([]string{prompt}, panel[:min(len(panel), f.Height-1)]...)
	}

	return panel, true
}
