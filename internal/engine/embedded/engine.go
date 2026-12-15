// Package embedded is the engine that runs uah-core's packages in process.
// It reproduces the runner's wiring (cmd/internal/agentrunner/run.go, as of
// unreal-agent-runner v0.1.1) behind uagent's harness, so runs keep every
// guard, the session lock, and the run records, and it adds what a
// subprocess cannot offer: messages, effort, model, and service tier changes
// that reach a live run.
package embedded

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uagent/harness"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/codexauth"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/sandbox"
	uahsession "github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

const tierPriority = "priority"

var errStopped = errors.New("the run has stopped")

// Config configures the engine.
type Config struct {
	// ComputerUse offers the private Codex desktop connection to the main TUI.
	ComputerUse bool
	StateDir    string
	// MaxDisk stops a run when the tool output its session keeps, from all
	// its runs, exceeds this many bytes (0 disables). The session's scratch
	// directories (session.ScratchDirNames) do not count.
	MaxDisk int64
	Logger  *slog.Logger
	// Provider is the session's provider; it decides whether /fast is offered.
	Provider string
	// Getenv reads credentials and SHELL (default os.Getenv).
	Getenv func(string) string
	// Providers replaces the runner's provider table, for tests.
	Providers []Provider
	// Hooks, when set, runs PreToolUse hooks before each tool call.
	Hooks *hooks.Runner
	// Sandbox, when set, is the policy Bash commands run under; its
	// Workspace is replaced by each request's. SandboxDir holds the
	// sandboxing shells.
	Sandbox    *sandbox.Policy
	SandboxDir string
	// Env is which environment variables commands get (the zero value is
	// all of them). It applies when Sandbox is set.
	Env sandbox.EnvPolicy
	// Compaction configures automatic compaction and the summary call; its
	// zero value never compacts automatically.
	Compaction compaction.Settings
	// WakeHold is how long a turn's results wait for a call still running
	// before it wakes the model (wake.go); 0 is 5 minutes. Tests shorten it.
	WakeHold time.Duration
	// MaxWait is how long wait_shell waits without a timeout, and the
	// longest timeout it takes (max_wait; 0: engine.DefaultMaxWait).
	MaxWait time.Duration
	// StreamIdleTimeout is how long a model stream may send no data line
	// before the request is retried; 0 is DefaultStreamIdleTimeout.
	StreamIdleTimeout time.Duration
	// ResponsesWebSocket sends openai-codex turn requests over the
	// Responses WebSocket (socket.go).
	ResponsesWebSocket bool
	// ContextWindow overrides the model catalog's context window (tokens).
	ContextWindow int64
	// Models is the model catalog: context windows and whether a model
	// gets apply_patch (nil: the catalog shipped with uah).
	Models *models.Manager
	// BeforeCompact, when set, runs as each compaction starts; an error
	// cancels the compaction. A PreCompact hook attaches here.
	BeforeCompact func(ctx context.Context, sessionID string, trigger compaction.Trigger) error
	// MCP, when set, offers its servers' tools; the engine closes it.
	MCP *mcp.Manager
	// InstructionFiles are the instruction files in the host prompt, in
	// order, so /context can list them.
	InstructionFiles []string
	// InstructionScope fixes the trusted project root and configured
	// fallback names at setup. HostPrompt distinguishes the original
	// prompt (including a child's role suffix) from a replacement.
	InstructionScope instructions.Scope
	HostPrompt       string
	// InstructionsOff is true when loading instruction files is turned off
	// (--no-instructions, or instructions.enabled = false), so context
	// preparation does not take the empty InstructionFiles for a workspace
	// without any.
	InstructionsOff bool
	// ContextModules are where context preparation's modules come from
	// besides the built-ins.
	ContextModules contextprep.Settings
	// ContextPreparation starts each new session, subagents' included,
	// with the prepared context (internal/contextprep) before its first
	// message.
	ContextPreparation bool
	// EffortUpdates changes the effort with a configuration update in the
	// history, where the model takes one (adaptive.go); UAH_EFFORT_UPDATES=off
	// turns it off. A session whose backend rejects them falls back to the
	// request's effort (effortfallback.go).
	EffortUpdates bool
	// RawImages leaves the images pasted into user messages as the tag
	// lines the history keeps, instead of giving the model each image
	// (images.go). The compaction lab sets it, so a captured request is
	// the history a compaction record covers.
	RawImages bool
	// AutoReview puts the auto-reviewer in front of the user for actions
	// that need approval (approvals_reviewer = "auto_review"), with Review's
	// model, effort, and timeout.
	AutoReview bool
	Review     review.Config
	// Approver decides how each command runs when Sandbox is set: the
	// rules and the approval policy. Nil applies no rules and asks for
	// escalations.
	Approver *approval.Approver
	// WebSearch offers the provider's hosted web search tool to a run on a
	// provider that has it (Provider.WebSearch), subagents' runs included.
	WebSearch bool
	// Verbosity is model_verbosity: low, medium, or high in place of the
	// model's default_verbosity, for a model whose catalog entry supports
	// verbosity ("": the default), as Codex's key.
	Verbosity string
	// AskUser offers request_user_input, Codex's blocking question tool,
	// to the main agent (and, refused, to its forks, which keep its tools):
	// a user drives the sessions, as in the TUI. A run asks through
	// Options.AskUser.
	AskUser bool
	// Goals offers Codex's goal tools (get_goal, create_goal, update_goal)
	// to the main agent (and, refused, to its forks). A run applies them
	// through Options.Goal.
	Goals bool
	// ReturnMemory returns the free heap to the OS when the engine's last
	// run ends (runs), so an idle process's footprint is its live heap
	// rather than its last run's peak.
	ReturnMemory bool
	// Tools is the tool policy: the tools every session on the engine may
	// use, subagents' included (policy.go). The zero Policy allows every
	// tool.
	Tools toolpolicy.Policy
	// NoSkills turns skills off: no skill is discovered, and none is
	// listed in the prompt or offered through SkillUse.
	NoSkills bool
	// NoSkillMentions keeps a message's "$name" from loading the skill
	// ([tui] skill_mentions = false, which also turns off the "$" menu).
	NoSkillMentions bool
	// NoToolBridge turns the tool bridge off ([tools] bridge = false):
	// commands cannot call the session's MCP tools with `uah tool`.
	NoToolBridge bool
	// Subagents, when set, offers its tools to the runs it attaches and
	// hears when the user interrupts a run; the engine closes it when it is
	// an io.Closer.
	Subagents engine.Subagents
	// Advisor configures the advisor tool (advisor.go); its zero value
	// has none.
	Advisor Advisor
}

// Engine runs the agent in process.
type Engine struct {
	cfg Config
	h   *harness.Harness
	// transcripts feed the auto-reviewer across a session's runs, by
	// session ID, so a subagent's review sees its own session.
	transcripts sync.Map
	// last are each session's latest model request, for /context.
	last lastRequests
	// models is cfg.Models, or a catalog of the bundled list.
	models *models.Manager
	// cacheKeys are the sessions whose prompt cache key is not their ID;
	// scopes the sessions with a Scope (engine.Scoper); advisors the
	// session trees whose advisor /advisor changed (advisorcmd.go);
	// advisorRuns whether each session's latest run offers the advisor,
	// and advisorUses the calls it made (AdvisorState).
	cacheKeys, scopes, advisors, advisorRuns, advisorUses sync.Map
	// transports are the model clients' connections, shared by every run.
	transports transports
	// inputs keeps one bounded request prefix across run-scoped clients.
	inputs responsesapi.InputCache
	// sockets are the sessions' Responses WebSockets, by session and base
	// URL (socket.go).
	sockets sync.Map
	// runs counts the runs in progress (Config.ReturnMemory).
	runs runs
	// shells are the sessions' background shells (shells.go), and bridges
	// their tool bridges (bridge.go).
	shells  shells
	bridges bridges
}

// Forget drops what the engine kept for a session that closed: the
// auto-reviewer's transcript, the last request for /context and the
// advisor, a cache key, scope, or /advisor choice it may have
// (engine.Forgetter), and its Responses WebSocket, and stops its
// background shells.
func (e *Engine) Forget(sessionID string) {
	e.inputs.Clear()
	e.shells.forget(sessionID)
	e.bridges.forget(sessionID)
	e.transcripts.Delete(sessionID)
	e.cacheKeys.Delete(sessionID)
	e.scopes.Delete(sessionID)
	e.advisors.Delete(sessionID)
	e.advisorRuns.Delete(sessionID)
	e.advisorUses.Delete(sessionID)
	e.last.forget(sessionID)
	e.forgetSockets(sessionID)
}

func New(cfg Config) *Engine {
	if cfg.ContextPreparation && cfg.Sandbox != nil && cfg.Sandbox.Workspace != "" {
		cfg.InstructionScope = cfg.InstructionScope.Bind(cfg.Sandbox.Workspace)
	}
	if cfg.Getenv == nil {
		cfg.Getenv = os.Getenv
	}
	catalog := cfg.Models
	if catalog == nil {
		catalog = models.New(models.Options{})
	}
	if cfg.Providers == nil {
		cfg.Providers = DefaultProviders()
	}
	if cfg.Approver == nil {
		cfg.Approver = approval.New(approval.Config{})
	}
	if cfg.MaxWait <= 0 {
		cfg.MaxWait = engine.DefaultMaxWait
	}
	e := &Engine{cfg: cfg, models: catalog}
	if cfg.ReturnMemory {
		e.runs.delay = releaseDelay
		e.runs.free = func() { e.inputs.Clear(); debug.FreeOSMemory() }
	}
	e.h = harness.New(harness.Config{
		Backend: backend{e}, StateDir: cfg.StateDir, Logger: cfg.Logger, Getenv: cfg.Getenv,
		MaxDisk: cfg.MaxDisk, DiskExclude: uahsession.ScratchDirNames(),
	})

	return e
}

func (e *Engine) Name() string { return "embedded" }

// MCPServers reports the MCP servers, starting them if needed.
func (e *Engine) MCPServers() []mcp.ServerStatus {
	if e.cfg.MCP == nil {
		return nil
	}

	return e.cfg.MCP.Status()
}

// MCP is the engine's MCP servers (engine.MCPClient); nil when none are
// configured.
func (e *Engine) MCP() *mcp.Manager { return e.cfg.MCP }

// StartMCP connects the MCP servers before the first run
// (engine.MCPStarter); runs then use the same connections.
func (e *Engine) StartMCP(ctx context.Context) []mcp.ServerStatus {
	if e.cfg.MCP == nil {
		return nil
	}

	return e.cfg.MCP.Started(ctx)
}

// Close stops the background shells, the subagents, and the MCP servers;
// a later run starts the servers again.
func (e *Engine) Close() error {
	e.inputs.Clear()
	e.shells.close()
	e.bridges.close()
	var errs []error
	if c, ok := e.cfg.Subagents.(io.Closer); ok {
		errs = append(errs, c.Close())
	}
	if e.cfg.MCP != nil {
		errs = append(errs, e.cfg.MCP.Close())
	}
	e.transports.m.Range(func(_, tr any) bool { tr.(*http.Transport).CloseIdleConnections(); return true }) //nolint:forcetypeassert // as transports.get
	e.sockets.Range(func(_, ws any) bool { _ = ws.(io.Closer).Close(); return true })                       //nolint:forcetypeassert // as socket

	return errors.Join(errs...)
}

// Priority reports whether the configured provider accepts priority
// processing (Provider.Priority).
func (e *Engine) Priority() bool {
	p, err := e.provider(e.cfg.Provider)

	return err == nil && p.Priority
}

// startKey carries a run's options and event sink to the backend.
type (
	startKey   struct{}
	startValue struct {
		opts engine.Options
		emit func(core.Event)
	}
)

func (e *Engine) Start(ctx context.Context, req core.Request, opts engine.Options, sink core.Sink) (engine.Run, error) {
	// Before uagent's preflight, which blocks an expired token.
	if err := codexauth.BeforeRun(ctx, req.Provider, e.cfg.Getenv); err != nil {
		return nil, fmt.Errorf("failed to start run: %w", err)
	}
	ls := &lockedSink{sink: sink, tap: e.transcript(req.SessionID).observe}
	r, err := e.h.Start(context.WithValue(ctx, startKey{}, startValue{opts: opts, emit: ls.emit}), req, ls.emit)
	if err != nil {
		return nil, fmt.Errorf("failed to start run: %w", err)
	}
	a, ok := r.Process().(*agent)
	if !ok {
		r.Kill()

		return nil, fmt.Errorf("unexpected process %T", r.Process())
	}

	live := &run{run: r, agent: a, subagents: e.cfg.Subagents, sessionID: req.SessionID}
	if e.cfg.ContextPreparation {
		return preparedRun{live}, nil
	}

	return live, nil
}

// transcript is the session's auto-review transcript.
func (e *Engine) transcript(sessionID string) *transcript {
	t, _ := e.transcripts.LoadOrStore(sessionID, newTranscript())

	return t.(*transcript) //nolint:forcetypeassert // the map holds only transcripts
}

func (e *Engine) provider(name string) (Provider, error) {
	for _, p := range e.cfg.Providers {
		if p.Name == name {
			return p, nil
		}
	}

	return Provider{}, fmt.Errorf("unsupported provider %q", name)
}

// run is a live embedded run.
type run struct {
	run       *harness.Run
	agent     *agent
	subagents engine.Subagents
	sessionID string
}

func (r *run) Send(in core.UserInput) error     { return r.agent.Send(in) }
func (r *run) SetEffort(effort string) error    { return r.agent.SetEffort(effort) }
func (r *run) SetModel(model string) error      { return r.agent.SetModel(model) }
func (r *run) SetServiceTier(tier string) error { return r.agent.SetServiceTier(tier) }
func (r *run) SetAdaptiveEffort(v string) error { return r.agent.SetAdaptiveEffort(v) }
func (r *run) SetMode(m approval.Mode) error    { return r.agent.SetMode(m) }
func (r *run) Compact(focus string) error       { return r.agent.Compact(focus) }
func (r *run) Clear(id string) error            { return r.agent.Clear(id) }

// Only runs with context preparation enabled need asynchronous delivery.
type preparedRun struct{ *run }

// Direct callers bypass the session's asynchronous reservation.
func (r preparedRun) Clear(id string) error {
	r.ReserveClear()

	return r.run.Clear(id)
}

func (r preparedRun) ReserveClear() { r.agent.compactor.reserveClear() }

func (r preparedRun) TurnReady(id string) { r.agent.compactor.turnReady(id) }

func (r preparedRun) ReserveAfterTool(batch []core.UserInput) bool {
	return r.agent.compactor.reserveAfterTool(batch)
}

func (r preparedRun) WithdrawAfterTool(id string) {
	r.agent.compactor.withdrawAfterTool(id)
}

func (r preparedRun) PrepareLive(ctx context.Context, in *core.UserInput, clearID string) func() error {
	return r.agent.prepareLive(ctx, in, clearID)
}

// Interrupt stops the run and its session's subagents' live runs, as the
// user expects of an interrupt.
func (r *run) Interrupt() {
	if r.subagents != nil {
		r.subagents.Interrupt(r.sessionID)
	}
	r.run.Interrupt()
}
func (r *run) Kill() { r.run.Kill() }

func (r *run) Wait() (core.Result, error) {
	result, err := r.run.Wait()
	if err != nil {
		return result, fmt.Errorf("failed to finish run: %w", err)
	}

	return result, nil
}

// lockedSink lets the engine add its own events to a run's stream: one
// goroutine at a time, and none after RunFinished.
type lockedSink struct {
	mu       sync.Mutex
	sink     core.Sink
	tap      func(core.Event) // sees every event first
	finished bool
}

func (s *lockedSink) emit(e core.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return
	}
	if _, ok := e.(core.RunFinished); ok {
		s.finished = true
	}
	if s.tap != nil {
		s.tap(e)
	}
	s.sink(e)
}

// Subagents is the engine's subagents, for a view that follows one.
func (e *Engine) Subagents() engine.Subagents { return e.cfg.Subagents }

// StopShell stops one of a session's background shells
// (engine.ShellStopper).
func (e *Engine) StopShell(sessionID, id string) error {
	_, err := e.shells.stop(sessionID, id, false)

	return err
}
