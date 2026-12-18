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
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/bashargs"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/sandbox"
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
				// The user decides what the reviewer cannot judge.
				if w.e.transcript(w.l.Request.SessionID).discardedContext() {
					return approval.AskUserBecause("Auto did not decide: context was cleared or rewound in this session, so desktop scripts need your approval.")
				}
				if what := unreadableCommand(p.Input); what != "" {
					return approval.AskUserBecause("Auto did not decide: the command " + what + ".")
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
// reviewer's cap, so a file that grew past it differs. current is checked
// first and after each file.
func verifyEvidence(files []review.FileEvidence, current func() error) error {
	if err := current(); err != nil {
		return err
	}
	for _, f := range files {
		if _, ok := readPinned(f); !ok {
			return errScriptChanged
		}
		if err := current(); err != nil {
			return err
		}
	}

	return nil
}

// readPinned is a pinned file's content, if its path still resolves to the
// same file and the content still hashes the same.
func readPinned(f review.FileEvidence) ([]byte, bool) {
	resolved, err := filepath.EvalSymlinks(f.Path)
	if err != nil || resolved != f.Resolved {
		return nil, false
	}
	// Never block on a FIFO or device that replaced the file.
	file, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxReviewOutput+1))
	sum := sha256.Sum256(data)

	return data, err == nil && hex.EncodeToString(sum[:]) == f.Hash
}

// dynamicCode is a deterministic check before and after an Auto review of a
// desktop script: code it runs that no one can read in advance. A match
// sends the script to the user; false positives only cost a prompt. It is
// a convenience filter, not a boundary against a deliberately adversarial
// model; the per-app grants only the user gives are. A code flag counts
// anywhere among an interpreter's arguments in the same command. In a
// desktop command, a match that starts in a span literalCode returns does
// not count when the pattern is exempt: there Python or Node gets its code
// written out in full, which the reviewer judges like a script file.
var dynamicCode = []struct {
	what   string
	re     *regexp.Regexp
	exempt bool
}{
	{"evaluates code (eval)", regexp.MustCompile(`\beval\b`), true},
	{"runs code from a string (exec, compile)", regexp.MustCompile(`\b(?:exec|compile)\s*\(`), false},
	{"runs code from a string (node -e)", regexp.MustCompile(`\bnode\b[^\n;|&]*?\s(?:-[A-Za-z]*[ep][A-Za-z]*|--eval|--print)\b`), true},
	{"runs code from a string (python -c)", regexp.MustCompile(`\bpython[0-9.]*\b[^\n;|&]*?\s-[A-Za-z]*c[A-Za-z]*\b`), true},
	{"runs a shell on a non-literal string (sh -c)", regexp.MustCompile(`\b(?:ba|da|k|z)?sh\b[^\n;|&]*?\s-[A-Za-z]*c[A-Za-z]*\s+[^'\s]`), false},
	{"fetches from the network (curl, wget, fetch, urllib, requests)", regexp.MustCompile(`\b(?:curl|wget|urllib)\b|\bfetch\s*\(|\brequests\.\w+\s*\(`), false},
	{"decodes base64", regexp.MustCompile(`\bbase64\b[^\n;|&]*?\s(?:-[A-Za-z]*[dD][A-Za-z]*|--decode)\b|b(?:64|32)decode\b|\batob\s*\(|\bBuffer\.from\s*\([^)]*base64`), false},
}

// continued is a shell line continuation.
var continued = regexp.MustCompile(`\\\r?\n`)

// unreadable reports what a text does that dynamicCode flags, or "".
// A backslash-newline is removed, as the shell removes it, also inside a
// word.
func unreadable(text string) string {
	return unreadableExcept(continued.ReplaceAllString(text, ""), nil)
}

// unreadableCommand is unreadable for a script prompt's arguments: the
// command, and its justification. Inline code that literalCode finds in
// the command alone, which is what runs, is exempt. Arguments that do not
// decode are checked as they are.
func unreadableCommand(input []byte) string {
	args, err := bashargs.Decode(string(input))
	if err != nil {
		return unreadable(string(input))
	}
	// The text is joined once, as unreadable joins it: joining again
	// could close up code a joined backslash left behind. The command
	// alone joins to the same prefix.
	text := continued.ReplaceAllString(args.Command+"\n"+args.Justification, "")

	return unreadableExcept(text, literalCode(continued.ReplaceAllString(args.Command, "")))
}

// unreadableExcept is unreadable for a joined text, where a match of an
// exempt pattern that starts in one of spans does not count. Every match
// start is tried, also one inside an earlier match.
func unreadableExcept(text string, spans []span) string {
	for _, p := range dynamicCode {
		for from := 0; from < len(text); {
			m := p.re.FindStringIndex(text[from:])
			if m == nil {
				break
			}
			start := from + m[0]
			if !p.exempt || !slices.ContainsFunc(spans, func(s span) bool { return s.from <= start && start < s.to }) {
				return p.what
			}
			from = start + 1
		}
	}

	return ""
}

// unreadablePinned reports what a file the reviewer read does that
// dynamicCode flags, or that the reviewer saw it only in part, or
// errScriptChanged. Every hashed file is checked for a change first, so a
// changed script is denied whatever order the reviewer read in.
func unreadablePinned(ctx context.Context, files []review.FileEvidence) (string, error) {
	what := ""
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if f.Hash == "" { // over the reader's cap: no hash to compare
			if what == "" {
				what = "the auto-reviewer could not read all of " + f.Path
			}

			continue
		}
		data, ok := readPinned(f)
		if !ok {
			return "", errScriptChanged
		}
		switch {
		case what != "":
		case f.Partial:
			what = "the auto-reviewer could not read all of " + f.Path
		default:
			if u := unreadable(string(data)); u != "" {
				what = f.Path + " " + u
			}
		}
	}

	return what, nil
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
// the desktop context, the permission mode, or a file the reviewer read.
// The context and mode are checked again after each file, so a /clear or
// a mode change while the files are read stops the rest. Submit checks the
// context and mode again under the locks, without file I/O there.
func (a *approvedCommand) check() error {
	return verifyEvidence(a.evidence, func() error {
		revision := a.revision
		if a.mode != nil {
			_, revision = a.mode.snapshot()
		}

		return a.current(revision)
	})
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

// desktopGate decides Bash calls with computer_use. It is nil when the
// run offers no Computer Use (no flag, headless, a subagent, a closed
// scope): checkBash then refuses every such call, and the shell tools
// run no desktop code.
type desktopGate struct {
	commands *commands
	mode     *modeCell
}

// desktopGate is the run's gate, nil without a desktop.
func (c *commands) desktopGate(mode *modeCell) *desktopGate {
	if c == nil || c.computer == nil {
		return nil
	}

	return &desktopGate{commands: c, mode: mode}
}

// admits reports whether a call may use the desktop: a new foreground
// call with a justification, under its response's live desktop request.
func (g *desktopGate) admits(ctx context.Context, args bashargs.Args) bool {
	return g != nil && !args.Background && strings.TrimSpace(args.Justification) != "" && g.commands.scriptAvailable(ctx)
}

// refusalError is a desktop call's refusal, its text as the model reads it.
type refusalError string

func (r refusalError) Error() string { return string(r) }

// begin starts a call's decision. For a desktop call it returns the gate
// and a context that a /clear or a mode change cancels, which withdraws
// its hooks and prompts; for any other call nil and ctx. Call done when
// the decision ends.
func (g *desktopGate) begin(ctx context.Context, args bashargs.Args) (desktop *desktopGate, _ context.Context, done context.CancelFunc, _ error) {
	if g == nil || !args.Desktop {
		return nil, ctx, func() {}, nil
	}
	ctx, cancel := g.commands.scriptDecision(ctx, g.mode)
	if ctx.Err() != nil {
		return g, ctx, cancel, refusalError("desktop context changed before approval")
	}

	return g, ctx, cancel, nil
}

// ownKill reports whether the call may take the shortcut for a kill of
// the session's own commands: never a desktop call, which is approved as
// a script.
func (g *desktopGate) ownKill() bool { return g == nil }

// decide approves the desktop script once the shell's approval d allowed
// the command, under the mode revision the decision started with. The
// record it returns is the launch guard (nil for any other call), which
// withCache checks right before the launch.
func (g *desktopGate) decide(ctx context.Context, call llm.ToolCall, args bashargs.Args, cwd string, d approval.Decision, sandboxed bool, revision uint64) (*approvedCommand, error) {
	if g == nil {
		return nil, nil //nolint:nilnil // no guard: the call does not use the desktop
	}
	if _, now := g.mode.snapshot(); now != revision {
		return nil, refusalError(scriptChanged)
	}
	approved, reason := g.commands.approveScript(ctx, args.Command, args.Justification, call.Arguments, cwd, d.Run == approval.Unsandboxed || !sandboxed, g.mode)
	if approved == nil {
		return nil, refusalError(reason)
	}

	return approved, nil
}

// ready refuses before launch preparation if the desktop context already
// changed. A nil guard is ready.
func (a *approvedCommand) ready() error {
	if a != nil && !a.live() {
		return errDesktopChanged
	}

	return nil
}

// launch runs the prepared launch. A desktop guard is checked first,
// after preparation that can block, and again in Submit with the mode
// locked, so a /clear or a mode change cannot slip in before the
// coordinator records the shell.
func (a *approvedCommand) launch(tc tool.Context, c *commands, run submit) tool.CallStatus {
	if a == nil {
		return run(tc)
	}
	if err := a.check(); err != nil {
		return tool.ErrorStatus(err.Error(), 0)
	}
	guard := &desktopSubmit{Context: tc, commands: c, approved: a}
	status := run(guard)
	if guard.stale != nil {
		return tool.ErrorStatus(guard.stale.Error(), 0)
	}

	return status
}

// desktopReview is what an Auto review does differently for a Bash call
// with computer_use (true) than for any other prompt.
type desktopReview bool

// declines reports whether the call is declined without a review: only
// Auto's reviewer approves a desktop script; no one else is asked.
func (d desktopReview) declines(reviewerDecides bool) bool { return bool(d) && !reviewerDecides }

// mark labels the review as a desktop script's and gives it read_file:
// only a desktop approval pins what read_file read. Its instructions
// differ, so it never shares a conversation (and its tools) with an
// ordinary review.
func (d desktopReview) mark(r *review.Request, escalated bool, read review.Reader) {
	if !d {
		return
	}
	r.Action.Tool = "Bash with computer_use"
	if escalated {
		r.Action.SandboxMode = string(sandbox.FullAccess)
	}
	r.Action.DesktopScript = true
	r.Read = read
}

// settle checks an allowing verdict on a desktop script before it is
// reported: a file it read that changed refuses, and one that runs
// unreadable code (dynamicCode) or that it read only in part leaves the
// script to the user. Otherwise it pins the files the reviewer read to the
// approval. A non-empty answer overrides the verdict's.
func (d desktopReview) settle(ctx context.Context, v review.Verdict) (review.Verdict, approval.Answer) {
	if !d || v.Outcome != review.Allow {
		return v, ""
	}
	what, err := unreadablePinned(ctx, v.Evidence)
	switch {
	case err != nil:
		v.Outcome, v.Reason = review.Deny, err.Error()

		return v, approval.DeclineBecause(err.Error())
	case what != "":
		v.Outcome, v.Reason = review.AskUser, what

		return v, approval.AskUserBecause("Auto did not decide: " + what + ".")
	}
	pinEvidence(ctx, v.Evidence)

	return v, ""
}
