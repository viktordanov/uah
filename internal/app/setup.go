package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/viktordanov/uah/internal/agents"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/shellenv"
	planusage "github.com/viktordanov/uah/internal/usage"
)

// Preview is what the screen needs before the user chooses a session:
// no engine and no session options.
type Preview struct {
	StateDir string
	Config   config.Config
	// Models is the session provider's model catalog, loaded from the cache.
	Models *models.Manager
	// Usage reads the subscription's usage for the session's provider; it
	// sends nothing until asked.
	Usage planusage.Reader
	// Sandbox is the policy the session's commands run under, with
	// absolute paths.
	Sandbox sandbox.Policy
}

// Result is everything needed to open a session.
type Result struct {
	Preview

	Engine  engine.Engine
	Options session.Options
}

// SetupPicker prepares the screen before the user chooses a session. It
// reads no instructions, hooks or prompt files and builds no engine, so
// their errors wait for the chosen session, which goes through Setup with
// its own model, workspace, tool policy and service tier.
func SetupPicker(ctx context.Context, in Inputs) (Preview, error) {
	c, err := resolveSetup(ctx, in)
	if err != nil {
		return Preview{}, err
	}
	c.catalog.Catalog(ctx, c.catalog.Provider(), models.Offline)

	return Preview{
		StateDir: c.stateDir, Config: c.cfg, Models: c.catalog, Usage: NewUsage(c.r.Settings, os.Getenv),
		Sandbox: absPolicy(c.r.Sandbox, c.in.Workspace),
	}, nil
}

// resolved is what Setup and SetupPicker resolve alike: the state
// directory, the resumed session, the workspace, the configuration, the
// settings, and the provider's model catalog.
type resolved struct {
	stateDir string
	in       Inputs // with the absolute workspace
	opts     session.Options
	cfg      config.Config
	r        Resolved
	catalog  *models.Manager
}

// resolveSetup resolves the inputs against the resumed session
// (in.SessionRef) and the configuration.
func resolveSetup(ctx context.Context, in Inputs) (resolved, error) {
	stateDir, err := filepath.Abs(in.StateDir)
	if err != nil {
		return resolved{}, fmt.Errorf("failed to resolve state dir: %w", err)
	}
	_ = writeStateIgnore(stateDir) // best effort: searches from ~ skip the sessions
	opts := session.Options{}
	resumed, err := identifySession(ctx, stateDir, in, &opts)
	if err != nil {
		return resolved{}, err
	}
	// Resolve then takes the absolute workspace as if it were the flag.
	if in.Workspace, err = filepath.Abs(workspaceFor(in, resumed)); err != nil {
		return resolved{}, fmt.Errorf("failed to resolve workspace: %w", err)
	}
	layers, err := config.LoadLayers(in.ConfigPath, in.Workspace)
	if err != nil {
		return resolved{}, usage(err)
	}
	cfg := layers.Merged()
	opts.Notices = append(opts.Notices, layers.Notices...)
	opts.Notices = append(opts.Notices, openNotices(in.Workspace)...)
	r, err := Resolve(in, resumed, cfg)
	if err != nil {
		return resolved{}, err
	}
	if err := checkComputer(in, r); err != nil {
		return resolved{}, usage(fmt.Errorf("--computer-use: %w", err))
	}

	return resolved{stateDir: stateDir, in: in, opts: opts, cfg: cfg, r: r, catalog: NewModels(stateDir, r.Settings, os.Getenv)}, nil
}

// Setup resolves the inputs against the resumed session (in.SessionRef) and
// the configuration, loads instructions and hooks, and builds the engine.
// Diagnostic logs go to logOutput.
func Setup(ctx context.Context, in Inputs, logOutput io.Writer) (Result, error) {
	c, err := resolveSetup(ctx, in)
	if err != nil {
		return Result{}, err
	}
	stateDir, in, opts, cfg, r, catalog := c.stateDir, c.in, c.opts, c.cfg, c.r, c.catalog
	if err := readCompactPrompt(&r); err != nil {
		return Result{}, err
	}
	if err := readReviewPolicy(&r); err != nil {
		return Result{}, err
	}
	base, err := readModelInstructions(cfg)
	if err != nil {
		return Result{}, err
	}
	rules, err := sessionInstructions(in.Workspace, cfg, r.Instructions)
	if err != nil {
		return Result{}, err
	}
	opts.Instructions = rules.loaded
	// The date is fixed when the session opens, so every request of the
	// session sends the same system message and hits the prompt cache.
	env := instructions.LocalEnvironment(in.Workspace, RealShell(), time.Now(), os.Getenv)
	r.Settings.SystemPrompt = instructions.HostPrompt(questionText(base, r), rules.text, env.String())
	if err := loadCatalog(ctx, &r, catalog); err != nil {
		return Result{}, err
	}
	opts.Settings, opts.Yolo, opts.Goals, opts.Tools = r.Settings, in.Yolo, r.Goals, r.Tools
	opts.Persistent = PersistentModes(catalog, r.Settings.Provider)
	cached := catalog.Cached(r.Settings.Provider)
	opts.Notices = append(opts.Notices, modelNotices(models.Describing(cached, r.Settings.Model), r)...)
	opts.Notices = append(opts.Notices, advisorNotices(cached, r)...)
	// The session's own files go to runDir; the model cache stays shared.
	runDir := cmp.Or(in.RunStateDir, stateDir)
	opts.SessionsDir = filepath.Join(runDir, "sessions")
	if opts.Hooks, err = loadHooks(cfg, in.Workspace, r.Tools.Restricted()); err != nil {
		return Result{}, err
	}
	if err := prepareSandbox(&r, &opts, in, stateDir); err != nil {
		return Result{}, fmt.Errorf("protect computer permissions: %w", err)
	}
	// The sandbox scripts run outside the sandbox, so they live in the
	// state directory, never in runDir (an ephemeral run's is under
	// $TMPDIR, which sandboxed commands write), and stay read-only to
	// sandboxed commands and patches wherever the state directory is.
	sandboxDir := filepath.Join(stateDir, "sandbox")
	r.Sandbox.ReadOnly = append(r.Sandbox.ReadOnly, sandboxDir)
	logger := slog.New(slog.NewTextHandler(logOutput, &slog.HandlerOptions{Level: LogLevels[in.LogLevel]}))
	servers, err := mcpManager(cfg, in.Workspace, logger, in.ConfigPath)
	if err != nil {
		return Result{}, err
	}
	approver, err := newApprover(r, cfg, in.Workspace)
	if err != nil {
		return Result{}, err
	}
	subagents := newAgents(r, cfg, in.Workspace, &opts, catalog)
	eng := newEngine(r, runDir, sandboxDir, logger, parts{servers: servers, approver: approver, subagents: subagents, models: catalog, context: ContextSettings(in.ConfigPath, cfg), scope: rules.scope, askUser: in.Interactive && r.RequestUserInput, computerUse: in.ComputerUse}, &opts)
	subagents.Bind(eng, opts) // children open exactly as this session does
	opts.Shell = userShell(r, cfg, sandboxDir, approver)

	return Result{StateDir: stateDir, Engine: eng, Options: opts, Config: cfg, Models: catalog, Usage: NewUsage(r.Settings, os.Getenv), Sandbox: r.Sandbox}, nil
}

// loadHooks builds the hook runner for the configured hooks (nil when there
// are none). With failClosed, as in a session under a tool policy, a
// PreToolUse or PermissionRequest hook that fails blocks its call.
func loadHooks(cfg config.Config, workspace string, failClosed bool) (*hooks.Runner, error) {
	list, err := cfg.HookList()
	if err != nil {
		return nil, usage(err)
	}
	if len(list) == 0 {
		return nil, nil //nolint:nilnil // a nil runner runs no hooks
	}
	trust, err := hooks.LoadTrust(HookTrustFile())
	if err != nil {
		return nil, usage(err)
	}
	runner, err := hooks.New(list, trust, workspace)
	if err != nil {
		return nil, usage(err)
	}
	if failClosed {
		runner.FailClosed()
	}

	return runner, nil
}

func prepareSandbox(r *Resolved, opts *session.Options, in Inputs, stateDir string) error {
	r.Sandbox = absPolicy(r.Sandbox, in.Workspace)
	var refused string
	if r.Advisor, refused = checkAdvisorProgram(r.Advisor, r.Sandbox); refused != "" {
		opts.Notices = append(opts.Notices, refused)
	}

	return protectComputerGrants(r, opts, stateDir, in.ComputerUse)
}

// A session without desktop access must not be able to write future grants.
func protectComputerGrants(r *Resolved, opts *session.Options, stateDir string, enabled bool) error {
	root := sandbox.ResolvePath(stateDir)
	if enabled {
		var err error
		root, err = filepath.EvalSymlinks(stateDir)
		if err != nil {
			return err
		}
	}
	dir := filepath.Join(root, "computer-permissions")
	r.Sandbox.ReadOnly = append(r.Sandbox.ReadOnly, dir)
	if !enabled {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Never chmod a symlink target or silently trust an existing shared directory.
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(st.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a private directory owned by the current user", dir)
	}
	opts.ComputerDir = dir

	return nil
}

func checkComputer(in Inputs, r Resolved) error {
	if !in.ComputerUse {
		return nil
	}
	if !in.Interactive {
		return errors.New("requires the interactive TUI; start it with uah --computer-use")
	}
	if !r.Tools.Allows(mcp.ComputerTool) {
		return errors.New("the tool policy disables computer_use")
	}

	return mcp.CheckComputer()
}

// parts are what Setup builds for the engine.
type parts struct {
	computerUse bool
	servers     *mcp.Manager
	approver    *approval.Approver
	subagents   *agents.Manager
	models      *models.Manager
	context     contextprep.Settings
	scope       instructions.Scope
	// askUser offers request_user_input (Inputs.Interactive).
	askUser bool
}

// newEngine builds the embedded engine for the resolved settings, with the
// run's state in stateDir and the sandbox scripts in sandboxDir.
func newEngine(r Resolved, stateDir, sandboxDir string, logger *slog.Logger, p parts, opts *session.Options) engine.Engine {
	ecfg := embedded.Config{
		StateDir: stateDir, MaxDisk: r.MaxDisk, Logger: logger, Provider: r.Settings.Provider, Hooks: opts.Hooks,
		Sandbox: &r.Sandbox, SandboxDir: sandboxDir, Env: r.Env, MCP: p.servers, ComputerUse: p.computerUse, Approver: p.approver, Models: p.models,
		ContextPreparation: r.ContextPreparation, ContextModules: p.context, EffortUpdates: r.EffortUpdates,
		AutoReview: r.ApprovalsReviewer == review.ReviewerAuto, Review: r.Review, WebSearch: r.WebSearch == WebSearchLive, Verbosity: r.Verbosity,
		InstructionScope: p.scope, HostPrompt: r.Settings.SystemPrompt,
		InstructionFiles: instructionFiles(opts.Instructions), InstructionsOff: !r.Instructions, MaxWait: r.MaxWait,
		Compaction: r.Compaction, ContextWindow: r.Settings.ContextWindow, StreamIdleTimeout: r.StreamIdle, ResponsesWebSocket: r.WebSocket,
		BeforeCompact: preCompactHook(opts.Hooks, r.Settings), Subagents: p.subagents, AskUser: p.askUser,
		Goals: !r.Goals.Disabled, ReturnMemory: true, Tools: r.Tools, NoSkills: r.NoSkills, NoSkillMentions: r.NoSkillMentions, NoToolBridge: r.NoToolBridge,
		Advisor: r.Advisor,
	}

	return embedded.New(ecfg)
}

// preCompactHook runs PreCompact hooks before each compaction; a block
// cancels it. It is nil without such hooks.
func preCompactHook(runner *hooks.Runner, s session.Settings) func(context.Context, string, compaction.Trigger) error {
	if !runner.Has(hooks.PreCompact, "") {
		return nil
	}

	return func(ctx context.Context, sessionID string, t compaction.Trigger) error {
		d := runner.Run(ctx, hooks.Input{
			Event: hooks.PreCompact, SessionID: sessionID, Cwd: s.Workspace, Model: s.Model, Effort: s.Effort, Trigger: string(t),
		})
		if d.Block {
			return fmt.Errorf("a PreCompact hook stopped the compaction: %s", d.Reason)
		}

		return nil
	}
}

// instructionFiles are the loaded instruction files' paths, for /context.
func instructionFiles(loaded *session.InstructionsLoaded) []string {
	if loaded == nil {
		return nil
	}

	return loaded.Files
}

// RealShell is the user's shell for commands: $SHELL, else the login
// shell, else /bin/sh (shellenv.Resolve).
func RealShell() string { return shellenv.Current(os.Getenv).Path }

// openNotices are the warnings a session opens with about the workspace
// and the environment: a project file to move, and the shell picked when
// $SHELL could not say.
func openNotices(workspace string) []string {
	var out []string
	for _, n := range []string{config.ProjectMoveNotice(workspace), shellNotice(shellenv.Current(os.Getenv))} {
		if n != "" {
			out = append(out, n)
		}
	}

	return out
}

// shellNotice tells the user which shell runs commands when $SHELL could
// not say, as when a service starts uah without the user's environment;
// "" when $SHELL did.
func shellNotice(sh shellenv.Shell) string {
	what := "SHELL is unset"
	if sh.Env != "" {
		what = fmt.Sprintf("SHELL (%s) is not an executable file", sh.Env)
	}
	switch sh.Source {
	case shellenv.FromLogin:
		return fmt.Sprintf("%s; commands run in %s (your login shell)", what, sh.Path)
	case shellenv.FromDefault:
		return fmt.Sprintf("%s and the login shell could not be read; commands run in %s", what, sh.Path)
	}

	return ""
}

// checkAdvisorProgram is the advisor, with its command dropped when its
// program is one the agent could change (sandbox.Policy.Changeable: in the
// workspace, a writable root, or the temporary directory, as the
// workspace-write mode has it, also when the session starts in another),
// checked by the path found in PATH, each link it leads through, and its real path (sandbox.Policy.ChangeableProgram), since the
// command runs outside the sandbox: a link the agent could change picks
// the program as surely as the file does. refused is the notice that says
// so. This warns as the session opens; each call finds the program again
// and checks both paths with the session's grants then, and runs the real
// path it checked, so an update behind the same link runs
// (advisorCommand.resolveProgram). A program PATH lacks is left for the
// call to look up (advisorCommandNotices warns of it).
func checkAdvisorProgram(a embedded.Advisor, p sandbox.Policy) (checked embedded.Advisor, refused string) {
	if a.Off || len(a.Command) == 0 {
		return a, ""
	}
	program := a.Command[0]
	if !filepath.IsAbs(program) {
		found, err := exec.LookPath(program)
		if err != nil {
			return a, "" // the notice warns of it, and the engine runs no name
		}
		if program, err = filepath.Abs(found); err != nil {
			return a, ""
		}
	}
	p.Mode = sandbox.WorkspaceWrite
	if path, changeable := p.ChangeableProgram(program); changeable {
		a.Command = nil
		a.Refused = fmt.Sprintf("its program, %s, is where the agent's commands can write", path)

		return a, fmt.Sprintf("advisor.command: %s is where the agent's commands can write, and the advisor runs outside the sandbox, "+
			"so the advisor is off; put the program, and any link to it, outside the workspace and the writable roots", path)
	}

	return a, ""
}

// absPolicy makes the policy's paths absolute: the workspace, and writable
// roots with ~ for the home directory and others relative to the workspace.
func absPolicy(p sandbox.Policy, workspace string) sandbox.Policy {
	p.Workspace = workspace
	roots := make([]string, 0, len(p.WritableRoots))
	for _, r := range p.WritableRoots {
		if rest, ok := strings.CutPrefix(r, "~"); ok && (rest == "" || strings.HasPrefix(rest, "/")) {
			if home, err := os.UserHomeDir(); err == nil {
				r = home + rest
			}
		}
		if !filepath.IsAbs(r) {
			r = filepath.Join(workspace, r)
		}
		roots = append(roots, filepath.Clean(r))
	}
	p.WritableRoots = roots

	return p
}

// HookTrustFile records the project hook commands the user approved.
func HookTrustFile() string { return filepath.Join(config.Dir(), "trusted-hooks.json") }

// readModelInstructions reads model_instructions_file, the base
// instructions in place of uah's default prompt, or returns "" when it
// questionText is the base instructions as the question tool's setting
// wants them: with the tool off, the default prompt (or a copy of it in
// model_instructions_file) says to ask in the final message, as before the
// tool ("": the default prompt as it is).
func questionText(base string, r Resolved) string {
	if r.RequestUserInput {
		return base
	}

	return instructions.WithoutQuestionTool(cmp.Or(base, instructions.DefaultPrompt))
}

// is not set. As in Codex, a missing or empty file is an error.
func readModelInstructions(cfg config.Config) (string, error) {
	if cfg.ModelInstructionsFile == "" {
		return "", nil
	}

	return readPrompt("model_instructions_file", cfg.ModelInstructionsFile)
}

func loadCatalog(ctx context.Context, r *Resolved, catalog *models.Manager) error {
	if r.Settings.ServiceTier == "ultrafast" {
		c := catalog.Catalog(ctx, catalog.Provider(), models.OnlineIfUncached)
		if r.DefaultModel {
			r.SettleModel(c)
		}
		if !c.OffersTier(r.Settings.Model, "ultrafast") {
			return fmt.Errorf("ultrafast is not offered for %s by the current login", r.Settings.Model)
		}
	} else if r.DefaultModel {
		// As Codex picks its default: the provider's list, cached for five
		// minutes, with the refresh bounded to five seconds.
		r.SettleModel(catalog.Catalog(ctx, catalog.Provider(), models.OnlineIfUncached))
	} else {
		catalog.Catalog(ctx, catalog.Provider(), models.Offline) // the cache only, no network
	}

	return nil
}
