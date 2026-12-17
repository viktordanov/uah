package embedded

import (
	"context"
	"errors"
	"fmt"

	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
)

// A script request belongs to a fresh model response, before any Bash
// hook or sandbox prompt. A restored call has no such request.
type scriptRequestKey struct{}

func (c *commands) requestScript(ctx context.Context) context.Context {
	generation := c.computer.Generation()
	if c.clearing != nil && c.clearing() {
		return ctx
	}

	return context.WithValue(ctx, scriptRequestKey{}, generation)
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
	generation, ok := requestGeneration(ctx)
	return c != nil && c.computer != nil && c.askScript != nil && ok && generation == c.computer.Generation()
}

func requestGeneration(ctx context.Context) (uint64, bool) {
	generation, ok := ctx.Value(scriptRequestKey{}).(uint64)
	return generation, ok
}

var errDesktopChanged = errors.New("desktop context changed before command submission")

// approvedCommand is what was approved for one desktop Bash call: the
// exact command and arguments, where it runs, and the desktop context of
// the request. check is the one gate before the shell is submitted, and
// the shell's Add hands the same record to bindScript. A later decision
// (a mode revision, the files a reviewer read) belongs here and in check.
// It lives in memory only: a restored session never has one.
type approvedCommand struct {
	command, args, cwd string
	generation         uint64 // of the request, before hooks
	script             *mcp.ComputerCommand
}

// live reports whether the desktop context the request was made in is
// still the current one.
func (a *approvedCommand) live() bool {
	return a.script.Generation() == a.generation && a.script.Current()
}

// check refuses the command if anything it was approved under changed.
func (a *approvedCommand) check() error {
	if !a.live() {
		return errDesktopChanged
	}

	return nil
}

func (c *commands) scriptDecision(ctx context.Context) (context.Context, context.CancelFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	if !c.scriptAvailable(ctx) {
		cancel()
		return ctx, cancel
	}
	if c.pendingScripts == nil {
		c.pendingScripts = make(map[context.Context]context.CancelFunc)
	}
	c.pendingScripts[ctx] = cancel

	return ctx, func() {
		cancel()
		c.mu.Lock()
		delete(c.pendingScripts, ctx)
		c.mu.Unlock()
	}
}

func (c *commands) approveScript(ctx context.Context, command, reason, args, cwd string) (*approvedCommand, string) {
	generation, _ := requestGeneration(ctx)
	script := c.computer.NewCommand(command)
	if ctx.Err() != nil {
		return nil, "desktop context changed before approval"
	}
	answer := c.askScript(ctx, approval.Prompt{
		Tool: mcp.ComputerTool, ComputerUse: true, Input: []byte(args),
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

	return &approvedCommand{command: command, args: args, cwd: cwd, generation: generation, script: script}, ""
}

// Submit generates the operation ID. Only a shell with this exact ID
// receives access at Add, never another invocation of the same command.
type desktopSubmit struct {
	tool.Context

	commands *commands
	approved *approvedCommand
}

func (s desktopSubmit) Submit(spec operation.Spec) operation.ID {
	id := s.Context.Submit(spec)
	if spec.Type == operation.TypeShell {
		s.commands.mu.Lock()
		if s.commands.approved == nil {
			s.commands.approved = make(map[operation.ID]*approvedCommand)
		}
		s.commands.approved[id] = s.approved
		s.commands.mu.Unlock()
	}

	return id
}
