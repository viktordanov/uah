package session

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/hooks"
)

// ApprovalRequested asks the user to approve a command. The session waits
// for Resolve with its ID; the agent waits with it.
type ApprovalRequested struct {
	ComputerUse    bool
	ComputerAccess approval.ComputerAccess
	At             time.Time
	ID             string
	Command        string
	Cwd            string
	Justification  string
	// Escalation is true when the command would run outside the sandbox;
	// false when a rule asks for approval of a sandboxed command.
	Escalation bool
	// ProposedPrefix, when set, can be allowed from now on.
	ProposedPrefix []string
	// MCPTool, when set, is the MCP tool asked about, which can be allowed
	// from now on (approval.ApproveTool).
	MCPTool string
	// GrantRoot, when set, is a directory the user can allow writes to
	// for the rest of the session (approval.ApproveGrant).
	GrantRoot string
}

// ApprovalResolved ends an approval: the user answered, or it was
// canceled (Decline) by an interrupt, the run's end, or Close.
type ApprovalResolved struct {
	At       time.Time
	ID       string
	Decision approval.Answer
}

func (e ApprovalRequested) OccurredAt() time.Time { return e.At }
func (e ApprovalResolved) OccurredAt() time.Time  { return e.At }

// Loop messages for approvals.
type (
	cmdAsk struct {
		ctx    context.Context
		id     string
		prompt approval.Prompt
		reply  chan approval.Answer
		// anytime is a prompt that may stay open while no run is live.
		anytime bool
	}
	// cmdAskGone withdraws a prompt whose ask ended: declined, or approved
	// when a rule added meanwhile allows it (approval.ErrNowAllowed).
	cmdAskGone struct {
		id     string
		answer approval.Answer
	}
	cmdResolve struct {
		id     string
		answer approval.Answer
	}
)

// Resolve answers a pending approval.
func (s *Session) Resolve(id string, answer approval.Answer) error {
	_, err := call[struct{}](s, cmdResolve{id: id, answer: answer})

	return err
}

// pending is an open approval: where its answer goes, and whether it may
// outlive the run (engine.Options.AskAnytime).
type pending struct {
	app     approval.ComputerAccess
	ctx     context.Context
	reply   chan approval.Answer
	anytime bool
}

// askFunc is how runs ask the user: through the session's events when the
// session is interactive, nil (deny) otherwise; Options.Ask wins over both.
// With anytime, the prompt may stay open after the run ends.
func (s *Session) askFunc(anytime bool) approval.Ask {
	if s.askOverride != nil {
		return s.askOverride
	}
	hooked := s.hooks.runner.Has(hooks.PermissionRequest, "")
	if !s.interactive && !hooked {
		return nil
	}
	base := s.hookInput(hooks.PermissionRequest) // read on the loop goroutine

	return func(ctx context.Context, p approval.Prompt) approval.Answer {
		if hooked {
			d := s.hooks.runner.Run(ctx, permissionInput(base, p))
			switch {
			case d.Block:
				return approval.Decline
			case d.Allow:
				if !p.ComputerUse {
					return approval.Approve
				}
			}
		}
		if !s.interactive {
			return approval.Decline
		}

		if p.ComputerUse && p.ComputerAccess.ID == "" && p.ScriptDecision != nil {
			// A canceled hook may fail open. Automated decisions bypass
			// onAsk, so check for withdrawal here too.
			if ctx.Err() != nil {
				return approval.Decline
			}
			answer := p.ScriptDecision(ctx)
			reason, ok := answer.AskReason()
			if !ok {
				return answer
			}
			p.ScriptDecision, p.Justification = nil, reason+"\n\n"+p.Justification
		}

		return s.ask(ctx, p, anytime)
	}
}

// permissionInput describes the prompt to a PermissionRequest hook as a tool
// call: a prompt's own tool (apply_patch or computer_use) with its input, an MCP tool by its
// name and arguments, anything else as Bash.
func permissionInput(in hooks.Input, p approval.Prompt) hooks.Input {
	if p.Tool != "" {
		in.ToolName, in.ToolInput = p.Tool, p.Input

		return in
	}
	name, args, _ := strings.Cut(p.Command, " ")
	if strings.HasPrefix(name, "mcp__") && json.Valid([]byte(args)) {
		in.ToolName, in.ToolInput = name, json.RawMessage(args)

		return in
	}
	input, err := json.Marshal(struct {
		Command       string `json:"command"`
		Justification string `json:"justification,omitempty"`
		Escalation    bool   `json:"sandbox_escalation,omitempty"`
	}{p.Command, p.Justification, p.Escalation})
	if err == nil {
		in.ToolName, in.ToolInput = "Bash", input
	}

	return in
}

// ask runs on the engine's goroutine: it hands the prompt to the loop and
// waits for the answer, declining when ctx ends or the session closes.
func (s *Session) ask(ctx context.Context, p approval.Prompt, anytime bool) approval.Answer {
	id := uuid.NewString()
	reply := make(chan approval.Answer, 1)
	select {
	case s.in <- cmdAsk{id: id, prompt: p, reply: reply, anytime: anytime, ctx: ctx}:
	case <-ctx.Done():
		return approval.Decline
	case <-s.done:
		return approval.Decline
	}
	select {
	case a := <-reply:
		return a
	case <-ctx.Done():
		answer := withdrawnAnswer(ctx)
		s.post(cmdAskGone{id: id, answer: answer})

		return answer
	case <-s.done:
		return approval.Decline
	}
}

func withdrawnAnswer(ctx context.Context) approval.Answer {
	if errors.Is(context.Cause(ctx), approval.ErrNowAllowed) {
		return approval.Approve
	}

	return approval.Decline
}

// onAsk records a pending approval and shows it, or declines at once while
// the session is closing, or, for a run's prompt, while no run is live.
func (s *Session) onAsk(c cmdAsk) {
	if c.ctx != nil && c.ctx.Err() != nil {
		c.reply <- withdrawnAnswer(c.ctx)

		return
	}
	live := s.state == StateRunning || (s.state == StateStarting && !s.interruptWhenStarted)
	if s.closeReply != nil || (!live && !c.anytime) {
		c.reply <- approval.Decline

		return
	}
	p := c.prompt
	if p.ComputerUse && s.clearPending {
		c.reply <- approval.Decline

		return
	}
	app := p.ComputerAccess
	if !p.ComputerUse || app.ID == "" {
		app = approval.ComputerAccess{}
	} else if !approval.ValidComputerID(app.ID) {
		// Never offer a one-time grant showing only the requested alias.
		c.reply <- approval.Decline

		return
	}
	app.Always = app.Always && s.computerDir != ""
	if answer := s.computerGrant(app); answer != "" {
		c.reply <- answer

		return
	}
	s.approvals[c.id] = pending{reply: c.reply, anytime: c.anytime, app: app, ctx: c.ctx}
	s.emit(ApprovalRequested{
		At: time.Now(), ID: c.id, Command: p.Command, Cwd: p.Cwd, Justification: p.Justification, ComputerUse: p.ComputerUse, ComputerAccess: app,
		Escalation: p.Escalation, ProposedPrefix: p.ProposedPrefix, MCPTool: p.MCPTool, GrantRoot: p.GrantRoot,
	})
}

// onResolve answers a pending approval.
func (s *Session) onResolve(c cmdResolve) error {
	p, ok := s.approvals[c.id]
	if !ok {
		return fmt.Errorf("no pending approval %q", c.id)
	}
	if p.ctx != nil && p.ctx.Err() != nil {
		// The user answer can reach the loop before the cancellation
		// message. Use the same decision regardless of arrival order.
		c.answer = withdrawnAnswer(p.ctx)
	} else if c.answer == approval.ApproveAppSession || c.answer == approval.ApproveAppAlways {
		c.answer = s.rememberComputer(p, c.answer)
	}
	s.answer(c.id, c.answer)

	return nil
}

// The session loop owns the in-memory grants. Read durable decisions on
// demand so removing a file revokes access even in an open session.
func (s *Session) computerGrant(a approval.ComputerAccess) approval.Answer {
	if a.Session && s.computerApps[a.ID] == grantRecord(a) {
		return approval.ApproveAppSession
	}
	if a.Always && s.computerDir != "" && matchesGrant(filepath.Join(s.computerDir, a.ID+".allow"), grantRecord(a)) {
		return approval.ApproveAppAlways
	}

	return ""
}

// The session loop must never wait for a FIFO writer or allocate based on
// the file size. Check the opened descriptor and reject trailing bytes.
func matchesGrant(path, record string) bool {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(record)) {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink != 1 {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(len(record))+1))

	return err == nil && string(data) == record
}

// Do not write the warning text to disk. A changed or removed warning
// requires a fresh decision; no-warning records keep their original format.
func grantRecord(app approval.ComputerAccess) string {
	if app.Warning == "" {
		return app.ID + "\n"
	}

	return fmt.Sprintf("%s\n%x\n", app.ID, sha256.Sum256([]byte(app.Warning)))
}

func (s *Session) rememberComputer(p pending, answer approval.Answer) approval.Answer {
	if p.ctx == nil || p.ctx.Err() != nil {
		return approval.Decline
	}
	if answer == approval.ApproveAppSession && p.app.Session {
		if s.computerApps == nil {
			s.computerApps = make(map[string]string)
		}
		s.computerApps[p.app.ID] = grantRecord(p.app)

		return answer
	}
	if answer != approval.ApproveAppAlways || !p.app.Always {
		return approval.Decline
	}
	if err := saveComputerGrant(s.computerDir, p.app); err != nil {
		s.emit(Notice{At: time.Now(), Level: LevelWarning, Message: "Could not save app access; allowing once: " + err.Error()})

		return approval.Approve
	}

	return answer
}

// One file per app avoids lost updates across concurrent uah processes.
func saveComputerGrant(dir string, app approval.ComputerAccess) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".grant-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(grantRecord(app))
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}

	return os.Rename(f.Name(), filepath.Join(dir, app.ID+".allow"))
}

// declinePending declines the pending approvals and cancels the pending
// questions, so a waiting run can stop: all of them, or only the run's,
// which end with it.
func (s *Session) declinePending(all bool) {
	s.cancelQuestions(all)
	for id, p := range s.approvals {
		if all || !p.anytime {
			s.answer(id, approval.Decline)
		}
	}
}

func (s *Session) answer(id string, a approval.Answer) {
	p, ok := s.approvals[id]
	if !ok {
		return
	}
	delete(s.approvals, id)
	p.reply <- a
	s.emit(ApprovalResolved{At: time.Now(), ID: id, Decision: a})
}
