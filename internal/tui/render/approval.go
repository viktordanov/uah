package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/tui/state"
)

type approvalLayout struct {
	request                  state.Approval
	width, height            int
	title, hint              string
	keys, labels             []string
	answers                  []approval.Answer
	app, lines, why, targets []string
	available, last          int
}

func (p *approvalLayout) add(key, label string, answer approval.Answer) {
	p.keys = append(p.keys, key)
	p.labels = append(p.labels, label)
	p.answers = append(p.answers, answer)
}

func (p *approvalLayout) command(a state.Approval, inner int) {
	p.title = "Run this command?"
	switch {
	case a.MCPTool != "":
		p.title = "Call this MCP tool?"
	case a.Escalation:
		p.title = "Run outside the sandbox?"
	}
	p.add("y", "Yes, proceed", approval.Approve)
	p.hint = "y yes"
	if len(a.Prefix) > 0 {
		p.add("s", "Yes, and don't ask again for commands that start with `"+approvalLabel(strings.Join(a.Prefix, " "))+"`", approval.ApprovePrefix)
		p.hint += " · s always for the prefix"
	}
	if a.MCPTool != "" {
		// Codex's MCP prompt says "Allow and don't ask me again".
		p.add("a", "Yes, and don't ask again for this tool", approval.ApproveTool)
		p.hint += " · a always for the tool"
	}
	if a.GrantRoot != "" {
		p.add("w", "Yes, and allow writes to "+approvalLabel(a.GrantRoot)+" for this session", approval.ApproveGrant)
		p.hint += " · w allow the directory"
	}
	p.add("n", "No, and tell the agent what to do differently", approval.Decline)
	p.targets = compactChoices(a, inner, p.keys, p.labels, p.answers)
	if a.Justification != "" {
		p.why = []string{"Reason: " + oneLine(a.Justification)}
	}
	command := strings.TrimRight(a.Command, "\n")
	for line := range strings.SplitSeq(command, "\n") {
		p.lines = append(p.lines, "$ "+untab(line))
		if len(p.lines)+len(p.why) > 8 {
			p.lines = append(p.lines, "…")
			break
		}
	}
	// Keep the compact command preview for ordinary prompts. If the
	// choices would overflow, page the entire command and grant together.
	if p.rows()+len(p.keys)+3 <= p.height {
		return
	}
	p.lines = nil
	for line := range strings.SplitSeq(command, "\n") {
		p.lines = append(p.lines, strings.Split(ansi.Hardwrap("$ "+untab(line), inner, true), "\n")...)
	}
	if len(p.why) > 0 {
		p.why = strings.Split(ansi.Hardwrap(p.why[0], inner, true), "\n")
	}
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

func (p *approvalLayout) desktop(a state.Approval, inner int) {
	p.title = "Allow computer use?"
	if id := a.ComputerAccess.ID; id != "" {
		p.app = strings.Split(ansi.Hardwrap("App: "+id, inner, true), "\n")
	}
	p.lines = strings.Split(ansi.Hardwrap(a.Command, inner, true), "\n")
	p.why = strings.Split(ansi.Hardwrap(ansi.Wordwrap(oneLine(a.Justification), inner, ""), inner, true), "\n")
	once, session, always := "Allow once", "Allow for this session", "Allow for all sessions"
	if inner < 4+len(always) {
		once, session, always = "Once", "Session", alwaysLabel
	}
	p.add("y", once, approval.Approve)
	if a.ComputerAccess.Session {
		p.add("s", session, approval.ApproveAppSession)
	}
	if a.ComputerAccess.Always {
		p.add("a", always, approval.ApproveAppAlways)
	}
	p.add("n", "Decline", approval.Decline)
}

// A command or desktop action may be a whole document. Wrap it once for
// navigation, fit checks and redraws. Selection only affects the controls.
func (c *Cache) approvalPages(a state.Approval, w, h int) *approvalLayout {
	if p := c.approval; p != nil && p.width == w && p.height == h && p.matches(a) {
		return p
	}
	a.Prefix = slices.Clone(a.Prefix)
	p := &approvalLayout{request: a, width: w, height: h}
	a = shownApproval(a)
	inner := max(w-4, 1)
	if a.ComputerUse {
		p.desktop(a, inner)
	} else {
		p.command(a, inner)
	}
	// Reserve the frame, spacer and all choices on every page. Never
	// reflow the text when enabling approval on the final page.
	p.available = h - 3 - len(p.keys) - len(p.app)
	if n := p.rows(); n > p.available {
		if p.available < 3 || w < panelMin {
			p.last = -1
		} else {
			p.available-- // page counter and navigation hint
			p.last = (n - 1) / p.available
		}
	}
	c.approval = p

	return p
}

func (p *approvalLayout) matches(a state.Approval) bool {
	r := p.request
	return r.ID == a.ID && r.Command == a.Command && r.Justification == a.Justification &&
		r.ComputerUse == a.ComputerUse && r.ComputerAccess == a.ComputerAccess &&
		r.Escalation == a.Escalation && r.GrantRoot == a.GrantRoot && r.MCPTool == a.MCPTool && slices.Equal(r.Prefix, a.Prefix)
}

func (p *approvalLayout) rows() int { return len(p.lines) + len(p.why) + len(p.targets) }

func (p *approvalLayout) row(st *Styles, i int) string {
	// Ordinary approvals put the reason first, desktop prompts put it last.
	if p.request.ComputerUse {
		if i < len(p.lines) {
			return st.bold.Render(p.lines[i])
		}
		return st.italic.Render(p.why[i-len(p.lines)])
	}
	if i < len(p.why) {
		return st.italic.Render(p.why[i])
	}
	i -= len(p.why)
	if i < len(p.lines) {
		if p.lines[i] == "…" {
			return st.dim.Render("…")
		}
		return st.bold.Render(p.lines[i])
	}

	return p.targets[i-len(p.lines)]
}

func (st *Styles) approvalPage(a state.Approval, p *approvalLayout, page int) []string {
	w := p.width
	inner := max(w-4, 1)
	var body []string
	for _, line := range p.app {
		body = append(body, st.bold.Render(line))
	}
	start, end := 0, p.rows()
	if p.last > 0 {
		page = min(max(page, 0), p.last)
		body = append(body, st.dim.Render(fmt.Sprintf("%d/%d · PgUp/PgDn", page+1, p.last+1)))
		start = page * p.available
		end = min(start+p.available, end)
	} else if p.last < 0 {
		end = min(end, p.height)
	}
	for i := start; i < end; i++ {
		body = append(body, p.row(st, i))
	}
	if p.last < 0 || w < panelMin {
		return st.panel(p.title, st.warn.Bold(true), body, "n decline", w)
	}
	if page < p.last {
		return st.panel(p.title, st.warn.Bold(true), body, "PgDn · n decline", w)
	}
	if a.Answered {
		return st.panel(p.title, st.warn.Bold(true), body, "answering…", w)
	}
	selected := slices.Index(p.answers, a.Selected)
	hint := p.hint
	if a.ComputerUse || a.Confirm {
		hint = "Select, then Enter"
		if a.ComputerUse && inner < 20 {
			hint = "Choose"
		}
		if selected >= 0 {
			hint = "Enter to confirm"
		}
	}
	if a.ComputerUse {
		hint += " · n or esc decline"
	} else {
		hint += " · n or esc no"
	}
	body = append(body, "")
	body = append(body, st.choiceRows(p.keys, p.labels, make([]string, len(p.keys)), selected, inner)...)

	return st.panel(p.title, st.warn.Bold(true), body, hint, w)
}

// LastApprovalPage is the first page where approval is allowed, or -1
// if the terminal cannot show the target and controls together.
func (c *Cache) LastApprovalPage(a state.Approval, w, h int) int {
	if w < panelMin || h < 1 {
		return -1
	}
	return c.approvalPages(a, w, h).last
}

// ApprovalFits reports whether the prompt can be reviewed without losing
// its command or controls to vertical clipping.
func (c *Cache) ApprovalFits(a state.Approval, w, h int) bool {
	return c.LastApprovalPage(a, w, h) >= 0
}

// ApprovalCoversTranscript also governs scrolling between terminal draws.
// Measure the current frame: a resize can move the panel in or out of
// the transcript before the next draw.
func (c *Cache) ApprovalCoversTranscript(s state.State, f Frame) bool {
	if _, ok := s.PendingApproval(); !ok {
		return false
	}
	if f.Width <= 0 || f.Height <= 0 {
		return true
	}

	top, bottom, _, composer := c.frameRows(s, f)

	return composer < 0 || len(top)+len(bottom) >= f.Height
}

// A short terminal gives up the composer and transcript before any part
// of the action. If even that isn't enough, show the target and wait.
func (c *Cache) approvalScreen(s state.State, f Frame, above int) ([]string, bool) {
	a, ok := s.PendingApproval()
	if !ok {
		c.approval = nil
		return nil, false
	}
	p := c.approvalPages(a, f.Width, f.Height)
	panel := c.styles.approvalPage(a, p, f.ApprovalPage)
	below := strings.Count(f.Composer, "\n") + 1 + 4
	if p.last == 0 && f.Width >= panelMin && above+len(panel)+below <= f.Height {
		return panel, false
	}
	if p.last < 0 || f.Width < panelMin || len(panel) > f.Height {
		prompt := ansi.Truncate("Enlarge to review · n to decline", f.Width, "…")
		panel = append([]string{prompt}, panel[:min(len(panel), f.Height-1)]...)
	}

	return panel, true
}

// shownApproval is the request as the panel shows it. The model and
// tools write its text, so a control or bidirectional character shows as
// an escape: none can move the cursor, restyle, or reorder the consent
// text the user reads. Line breaks and tabs keep their meaning.
func shownApproval(a state.Approval) state.Approval {
	a.Command, a.Justification, a.GrantRoot, a.MCPTool = panelText(a.Command), panelText(a.Justification), panelText(a.GrantRoot), panelText(a.MCPTool)
	a.ComputerAccess.ID = panelText(a.ComputerAccess.ID)
	a.Prefix = slices.Clone(a.Prefix)
	for i, w := range a.Prefix {
		a.Prefix[i] = panelText(w)
	}

	return a
}

func panelText(s string) string {
	if !strings.ContainsFunc(s, unsafeRune) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !unsafeRune(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}

	return b.String()
}

// unsafeRune reports a C0 or C1 control other than a line break or tab, DEL,
// or a bidirectional embedding, override or isolate.
func unsafeRune(r rune) bool {
	return r < 0x20 && r != '\n' && r != '\t' || r == 0x7f || r >= 0x80 && r <= 0x9f ||
		r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
}
