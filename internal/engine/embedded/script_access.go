package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/review"
)

// Only a command can use this path. App access always goes through
// the ordinary session grants. PermissionRequest hooks can still veto.
func (w *wiring) scriptPermission(cwd string) approval.Ask {
	return func(ctx context.Context, p approval.Prompt) approval.Answer {
		mode, revision := w.mode.snapshot()
		p.Cwd = cwd
		switch mode {
		case approval.ModeYolo:
			p.ScriptDecision = func(context.Context) approval.Answer { return approval.Approve }
		case approval.ModeAuto:
			p.ScriptDecision = func(ctx context.Context) approval.Answer {
				if _, now := w.mode.snapshot(); now != revision || w.reviewScript == nil {
					return approval.Decline
				}
				limits := w.e.cfg.Review.Limits
				if limits == (review.Limits{}) {
					limits = review.DefaultLimits
				}
				if limits.ActionBytes > 0 && (len(p.Input) > limits.ActionBytes || len(p.Justification) > limits.ActionBytes) {
					return approval.DeclineBecause("Desktop command too long to review in full. Submit a shorter command or put the script in a file the reviewer can inspect.")
				}
				p.ScriptDecision = nil

				return w.reviewScript(ctx, p)
			}
		case approval.ModeReadOnly, approval.ModeWorkspace:
		}
		answer := w.askHuman(ctx, p)
		if _, now := w.mode.snapshot(); now != revision {
			return approval.DeclineBecause("Permission mode changed during desktop approval; submit a fresh command.")
		}

		return answer
	}
}

// A script request belongs to a fresh model response, before any Bash
// hook or sandbox prompt. A restored call has no such request.
type scriptRequestKey struct{}

type scriptRequest struct{ generation, revision uint64 }

func (c *commands) requestScript(ctx context.Context, mode *modeCell) context.Context {
	return c.requestScripts(mode)(ctx)
}

// requestScripts takes the desktop generation and permission mode once for
// a response, so each of its Bash calls requests under the same ones, even
// if the mode changes while its siblings' decisions start.
func (c *commands) requestScripts(mode *modeCell) func(context.Context) context.Context {
	_, revision := mode.snapshot()
	generation := c.computer.Generation()
	if c.clearing != nil && c.clearing() {
		return func(ctx context.Context) context.Context { return ctx }
	}
	request := scriptRequest{generation, revision}

	return func(ctx context.Context) context.Context { return context.WithValue(ctx, scriptRequestKey{}, request) }
}

// A clear withdraws shell and desktop prompts together, including any
// PermissionRequest hooks. No stale shell prompt may save a prefix rule.
func (c *commands) forgetDesktop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cancel := range c.pendingScripts {
		cancel()
	}
	c.computer.ForgetObservation()
}

func (c *commands) scriptAvailable(ctx context.Context) bool {
	request, ok := scriptRequestOf(ctx)
	return c != nil && c.computer != nil && c.askScript != nil && ok && request.generation == c.computer.Generation()
}

func scriptRequestOf(ctx context.Context) (scriptRequest, bool) {
	request, ok := ctx.Value(scriptRequestKey{}).(scriptRequest)
	return request, ok
}

// Register the same cancellation for a clear and for a mode change. Both
// must withdraw outstanding hooks and prompts before the session can resolve them.
func (c *commands) scriptDecision(ctx context.Context, mode *modeCell) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mode.mu.Lock()
	defer mode.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	request, _ := ctx.Value(scriptRequestKey{}).(scriptRequest)
	if !c.scriptAvailable(ctx) || request.revision != mode.revision {
		cancel()
		return ctx, cancel
	}
	if c.pendingScripts == nil {
		c.pendingScripts = make(map[context.Context]context.CancelFunc)
	}
	c.pendingScripts[ctx] = cancel
	if mode.pendingScripts == nil {
		mode.pendingScripts = make(map[context.Context]context.CancelFunc)
	}
	mode.pendingScripts[ctx] = cancel

	return ctx, func() {
		cancel()
		c.mu.Lock()
		delete(c.pendingScripts, ctx)
		c.mu.Unlock()
		mode.mu.Lock()
		delete(mode.pendingScripts, ctx)
		mode.mu.Unlock()
	}
}

func (c *commands) approveScript(ctx context.Context, command, reason, args, cwd string, unsandboxed bool, mode *modeCell) (*approvedCommand, string) {
	request, _ := scriptRequestOf(ctx)
	script := c.computer.NewCommand(command)
	if ctx.Err() != nil {
		return nil, "desktop context changed before approval"
	}
	pinned := &evidenceSink{}
	answer := c.askScript(context.WithValue(ctx, evidenceKey{}, pinned), approval.Prompt{
		Tool: mcp.ComputerTool, Escalation: unsandboxed, ComputerUse: true, Input: []byte(args),
		Command:       fmt.Sprintf("Allow Computer Use from this command?\n%q", command),
		Justification: "This command and its children can read and control apps using your app permissions. Results go to the command. Reason: " + reason,
	})
	if ctx.Err() != nil || !script.Current() {
		return nil, "desktop context changed during command approval"
	}
	if answer != approval.Approve {
		if why, ok := answer.DeclineReason(); ok {
			return nil, why
		}
		return nil, "computer use from this command not approved"
	}

	return &approvedCommand{
		command: command, args: args, cwd: cwd, generation: request.generation, revision: request.revision,
		mode: mode, script: script, evidence: pinned.take(),
	}, ""
}

// evidenceKey carries the sink for an Auto reviewer's file reads from a
// desktop request to its review.
type evidenceKey struct{}

// evidenceSink holds the files the reviewer that approved a desktop
// command read with read_file. YOLO and a person leave it empty.
type evidenceSink struct {
	mu    sync.Mutex
	files []review.FileEvidence
}

func (s *evidenceSink) take() []review.FileEvidence {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.files)
}

// pinEvidence records an allowing review's file reads for the desktop
// request ctx belongs to.
func pinEvidence(ctx context.Context, files []review.FileEvidence) {
	if s, ok := ctx.Value(evidenceKey{}).(*evidenceSink); ok {
		s.mu.Lock()
		s.files = slices.Clone(files)
		s.mu.Unlock()
	}
}

// errScriptChanged refuses a command whose reviewed files changed.
var errScriptChanged = errors.New("script changed after review; submit again")

// verifyEvidence checks that each pinned path still resolves to the same
// file with the same content. It reads at most one byte past the
// reviewer's cap, so a file that grew past it differs.
func verifyEvidence(files []review.FileEvidence) error {
	for _, f := range files {
		resolved, err := filepath.EvalSymlinks(f.Path)
		if err != nil || resolved != f.Resolved {
			return errScriptChanged
		}
		// Never block on a FIFO or device that replaced the file.
		file, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return errScriptChanged
		}
		if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
			_ = file.Close()

			return errScriptChanged
		}
		h := sha256.New()
		_, err = io.Copy(h, io.LimitReader(file, maxReviewOutput+1))
		_ = file.Close()
		if err != nil || hex.EncodeToString(h.Sum(nil)) != f.Hash {
			return errScriptChanged
		}
	}

	return nil
}

const scriptChanged = "Desktop context or permission mode changed before command submission; submit a fresh command."

var errDesktopChanged = errors.New("desktop context or permission mode changed before command submission; submit a fresh command")

// approvedCommand is what was approved for one desktop Bash call: the
// exact command and arguments, where it runs, the desktop generation and
// permission mode revision of the request, and the files an Auto reviewer
// read. check is the gate at submission, and the shell's Add hands the
// same record to bindScript. It lives in memory only: a restored session
// never has one.
type approvedCommand struct {
	command, args, cwd string
	generation         uint64 // of the request, before hooks
	revision           uint64 // permission mode revision of the request
	mode               *modeCell
	script             *mcp.ComputerCommand
	// evidence is what an Auto reviewer read with read_file.
	evidence []review.FileEvidence
}

// live reports whether the desktop context the request was made in is
// still the current one.
func (a *approvedCommand) live() bool {
	return a.script.Generation() == a.generation && a.script.Current()
}

// check refuses the command if anything it was approved under changed:
// the desktop context, the permission mode (revision is its current one),
// or a file the reviewer read. Submit checks the context and mode again
// under the locks, without file I/O there.
func (a *approvedCommand) check(revision uint64) error {
	if err := a.current(revision); err != nil {
		return err
	}

	return verifyEvidence(a.evidence)
}

// current reports whether the desktop context and permission mode are
// still the ones the command was approved under.
func (a *approvedCommand) current(revision uint64) error {
	if !a.live() || revision != a.revision {
		return errDesktopChanged
	}

	return nil
}

// Submit generates the operation ID. Only a shell with this exact ID
// receives access at Add, never another invocation of the same command.
type desktopSubmit struct {
	tool.Context

	commands *commands
	approved *approvedCommand
	stale    error
}

func (s *desktopSubmit) Submit(spec operation.Spec) operation.ID {
	// Cache preparation or building a sandbox may have blocked. Serialize
	// the coordinator's in-memory append with both /clear and mode changes.
	s.commands.mu.Lock()
	defer s.commands.mu.Unlock()
	mode := s.approved.mode
	mode.mu.Lock()
	defer mode.mu.Unlock()
	if err := s.approved.current(mode.revision); err != nil {
		s.stale = err

		return ""
	}
	id := s.Context.Submit(spec)
	if spec.Type == operation.TypeShell {
		if s.commands.approved == nil {
			s.commands.approved = make(map[operation.ID]*approvedCommand)
		}
		s.commands.approved[id] = s.approved
	}

	return id
}
