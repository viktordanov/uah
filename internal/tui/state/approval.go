package state

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/engine"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/session"
)

// Approval is a command waiting for the user's approval. The first pending
// one shows as the approval overlay.
type Approval struct {
	ComputerUse bool
	// Confirm requires a distinct key after selecting an affirmative answer.
	Confirm        bool
	Selected       approval.Answer
	ComputerAccess approval.ComputerAccess
	ID             string
	Command        string
	Justification  string
	// Escalation is true when the command would run outside the sandbox.
	Escalation bool
	// Prefix, when set, offers "don't ask again" for it.
	Prefix []string
	// MCPTool, when set, offers "don't ask again" for this MCP tool.
	MCPTool string
	// GrantRoot, when set, offers to allow writes to it for the session.
	GrantRoot string
	// Answered hides the choices once the answer is on its way.
	Answered bool
	Since    time.Time
}

// SelectAccess highlights a choice without resolving the request.
type SelectAccess struct{ Scope approval.Answer }

func (s *State) selectAccess(e SelectAccess) {
	if a, ok := s.PendingApproval(); ok && (a.ComputerUse || a.Confirm) && !a.Answered {
		s.Approvals[0].Selected = e.Scope
	}
}

// Answer is the user's choice in the approval overlay.
type Answer struct{ Answer approval.Answer }

// EffResolve answers a pending approval.
type EffResolve struct {
	ID     string
	Answer approval.Answer
}

func (EffResolve) effect() {}

// PendingApproval is the approval the overlay shows, if any.
func (s State) PendingApproval() (Approval, bool) {
	if len(s.Approvals) == 0 {
		return Approval{}, false
	}

	return s.Approvals[0], true
}

func (s *State) requestApproval(e session.ApprovalRequested) {
	s.Approvals = append(s.Approvals, Approval{
		ID: e.ID, Command: e.Command, Justification: e.Justification, Escalation: e.Escalation, Prefix: e.ProposedPrefix,
		MCPTool: e.MCPTool, GrantRoot: e.GrantRoot, Since: e.At, ComputerUse: e.ComputerUse,
		ComputerAccess: e.ComputerAccess, Confirm: s.approvalSeen,
	})
	s.approvalSeen = true
	s.toBottom()
}

// resolveApproval closes the approval and records the answer in the
// transcript, as Codex does.
func (s *State) resolveApproval(e session.ApprovalResolved) {
	i := slices.IndexFunc(s.Approvals, func(a Approval) bool { return a.ID == e.ID })
	if i < 0 {
		return
	}
	a := s.Approvals[i]
	s.Approvals = slices.Delete(s.Approvals, i, i+1)
	command := oneLine(a.Command)
	if a.ComputerUse {
		// Desktop prompts quote arguments, including the script name.
		// Flatten prompt lines without changing spaces inside quotes.
		command = strings.ReplaceAll(a.Command, "\n", " ")
	}
	// The answer goes under the call it answered, as the auto-reviewer's
	// does; a line of its own only when the call is not in the transcript.
	var note, line string
	switch e.Decision {
	case approval.Approve:
		note, line = "approved by you", "✔ approved: "+command
	case approval.ApproveAppSession:
		s.notice(session.LevelInfo, "✔ allowed for this session: "+a.ComputerAccess.ID)
	case approval.ApproveAppAlways:
		s.notice(session.LevelInfo, "✔ allowed for all sessions: "+a.ComputerAccess.ID)
	case approval.ApprovePrefix:
		prefix := "commands that start with `" + strings.Join(a.Prefix, " ") + "`"
		note, line = "approved by you, and from now on "+prefix, "✔ approved, and from now on "+prefix+": "+command
	case approval.ApproveTool:
		note, line = "approved by you, and from now on the tool "+a.MCPTool, "✔ approved, and from now on the tool "+a.MCPTool+": "+command
	case approval.ApproveGrant:
		note, line = "approved by you, and writes to "+a.GrantRoot+" for this session", "✔ approved, and writes to "+a.GrantRoot+" for this session: "+command
	case approval.Decline:
		if !s.attachApproval(a.Command, "declined by you", true) {
			s.routine(session.LevelWarning, "✗ declined: "+command)
		}
	}
	if note != "" && !s.attachApproval(a.Command, note, false) {
		s.routine(session.LevelInfo, line)
	}
}

// answer sends the user's choice for the pending approval once.
func (s *State) answer(e Answer) (State, []Effect) {
	if len(s.Approvals) == 0 || s.Approvals[0].Answered {
		return *s, nil
	}
	a := &s.Approvals[0]
	if (e.Answer == approval.ApproveAppSession && !a.ComputerAccess.Session) ||
		(e.Answer == approval.ApproveAppAlways && !a.ComputerAccess.Always) {
		return *s, nil
	}
	if (e.Answer == approval.ApprovePrefix && len(a.Prefix) == 0) || (e.Answer == approval.ApproveTool && a.MCPTool == "") ||
		(e.Answer == approval.ApproveGrant && a.GrantRoot == "") {
		return *s, nil
	}
	a.Answered = true

	return *s, []Effect{EffResolve{ID: a.ID, Answer: e.Answer}}
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// onAutoReviewed shows the auto-reviewer's verdict under the call it
// decided, a denial marking the call Denied; a line of its own when the
// call is not in the transcript, and nothing extra when it left the
// choice to the user.
func (s *State) onAutoReviewed(e engine.AutoReviewed) {
	switch e.Outcome {
	case "allow":
		if s.attachApproval(e.Command, fmt.Sprintf("auto-approved · %s risk · %s", e.Risk, oneLine(e.Reason)), false) {
			return
		}
		s.routine(session.LevelInfo, fmt.Sprintf("auto-approved (%s risk): %s — %s", e.Risk, oneLine(e.Command), e.Reason))
	case "deny":
		if s.attachApproval(e.Command, fmt.Sprintf("auto-review denied · %s risk · %s", e.Risk, oneLine(e.Reason)), true) {
			return
		}
		s.notice(session.LevelWarning, fmt.Sprintf("auto-review denied (%s risk): %s — %s", e.Risk, oneLine(e.Command), e.Reason))
	}
}
