package embedded

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/viktordanov/uah-core/harness/contextbuilder"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
)

// The runner's defaults.
const (
	toolHeartbeatInterval = 10 * time.Minute
	exitInterrupted       = 130
)

// backend is the harness.Backend that starts the coordinator in process.
type backend struct{ e *Engine }

// Start reproduces the runner's Run: provider client, session store, tools,
// inbox, context builder, and coordinator. It never loads the workspace .env.
func (b backend) Start(ctx context.Context, l harness.Launch) (harness.Process, error) {
	start, _ := ctx.Value(startKey{}).(startValue)
	w := &wiring{
		e: b.e, l: l, getenv: b.e.cfg.Getenv, emit: start.emit, notify: start.opts.Notify, ask: start.opts.Ask,
		askHuman: start.opts.Ask, askAnytime: start.opts.AskAnytime, askUser: start.opts.AskUser, askUserAnytime: start.opts.AskUserAnytime, goal: start.opts.Goal, inject: start.opts.Inject,
		tier: start.opts.ServiceTier, adaptive: start.opts.AdaptiveEffort, settings: start.opts.Settings,
		subagent: start.opts.Subagent, mode: newModeCell(start.opts, b.e.cfg), grants: start.opts.Grants, cacheLease: start.opts.CacheLease,
	}
	b.e.runs.started()
	a, err := w.start(ctx, start.opts)
	if err != nil {
		b.e.runs.ended()
		err = errors.Join(err, w.cleanup())
		_ = l.Stdout.Close()

		return nil, err
	}
	if hook := onStart.Load(); hook != nil {
		(*hook)(w, a)
	}

	return a, nil
}

// wiring holds what a starting run has opened, so a failure can close it.
// Each step that opens a resource adds its closer; once the coordinator
// starts, its goroutine owns them.
type wiring struct {
	subagent bool
	e        *Engine
	l        harness.Launch
	getenv   func(string) string
	emit     func(core.Event)
	// notify reaches the session after the run ends (nil: emit only).
	notify func(core.Event)
	ask    approval.Ask
	// reviewScript is the reviewer before command allow rules or scope grants.
	reviewScript approval.Ask
	// askHuman keeps application consent independent in all modes.
	askHuman approval.Ask
	// askAnytime asks the user also after the run ends: subagents' approvals
	// go to it, after their own auto-review.
	askAnytime approval.Ask
	// askUser asks the user the agent's questions (request_user_input).
	askUser engine.AskUser
	// askUserAnytime asks the user also after the run ends: subagents'
	// questions go to it.
	askUserAnytime engine.AskUser
	// goal answers the goal tools with the session's goal.
	goal engine.GoalTool
	// inject gives the session's agent a message without a turn of its own.
	inject func(string) (func(), bool)
	// tier and adaptive are the run's service tier and adaptive effort
	// when it started; settings the session's live settings
	// (engine.Options.Settings, nil: none), which subagents start with
	// (parentSettings).
	tier     string
	adaptive string
	settings func() engine.LiveSettings
	// mode is the run's permission mode, which Run.SetMode changes.
	mode *modeCell
	// prepared holds the effective developer messages at the last submit.
	prepared *preparedState
	// grants are the session's grants (engine.Options.Grants), whose
	// directories each command's and patch's policy adds (policy).
	grants     *sandbox.Grants
	cacheLease session.GoCacheLease
	// bash, when set, is the definition before the mode-specific notes.
	bash *llm.Tool
	// opAllowed, under a tool policy, reports whether an operation the
	// coordinator adds may run (policyOperations).
	opAllowed func(operation.Operation) bool
	// commands follows the run's commands: their process groups, and the
	// scope's limit on each (commands.go).
	commands *commands
	// shellSession is the session's background shells, which the run's
	// starts go to (shells.attach).
	shellSession *sessionShells
	// mcpRun bounds tool calls, including jobs restored from the session.
	mcpRun mcpRun
	// bridge is the session's tool bridge when the run offers it
	// (bridge.go): its socket and bin directory go into every policy.
	bridge  *bridge
	closers []closer
}

// closer releases something a starting run opened. One that saves the
// session's state fails the run when it fails; the others' errors are
// dropped.
type closer struct {
	close func() error
	saves bool
}

// closeAll runs the closers in reverse and returns the saving ones' errors.
func closeAll(closers []closer) error {
	var errs []error
	for _, c := range slices.Backward(closers) {
		if err := c.close(); err != nil && c.saves {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("failed to save the session: %w", err)
	}

	return nil
}

// cleanup closes what a failed start opened.
func (w *wiring) cleanup() error {
	err := closeAll(w.closers)
	w.closers = nil

	return err
}

// start opens the run's resources in the runner's order and starts the
// coordinator.
func (w *wiring) start(ctx context.Context, opts engine.Options) (*agent, error) {
	req := w.l.Request
	messages, err := requestMessages(req)
	if err != nil {
		return nil, err
	}
	if req.SessionID == "" {
		req.SessionID = uuid.NewString() // as openStore would, so the prepared context knows it
	}
	messages = w.withMentions(req, messages)
	model, sw, err := w.client(req, opts)
	if err != nil {
		return nil, err
	}
	recorder := w.e.last.recorder(req.SessionID)
	w.closers = append(w.closers, closer{close: sw.Close}, closer{close: recorder.close})
	// The auto-reviewer's view is each turn request as sent (transcript.seen).
	view := w.e.transcript(req.SessionID)
	sending, sent, endView := view.openRun()
	w.closers = append(w.closers, closer{close: func() error { endView(); return nil }})
	sw.seen, sw.sending, sw.sent, sw.cacheKey = recorder.record, sending, sent, w.e.cacheKey(req.SessionID)
	if w.e.cfg.AutoReview || w.ask != nil || w.mode.get().ReviewerDecides() {
		w.ask = w.reviewedAsk(sw, req) //nolint:contextcheck,nolintlint // on Linux, the sandbox probes bwrap once per process, with its own timeout; not on darwin
	}
	w.reviewScript = w.ask
	if sc := w.e.scope(req.SessionID); sc != nil && sc.NeverAsk {
		w.ask = neverAsk
	} else if sc != nil && len(sc.Approve) > 0 {
		w.ask = sc.ask(w.ask, w.mode.get) // before the auto-reviewer, as a rule would be
	}
	s, err := w.openStore(ctx, req, messages, opts)
	if err != nil {
		return nil, err
	}
	w.doneForkNote(req, s)
	if sw.searches, err = w.searchLog(req.Provider, string(s.id)); err != nil {
		return nil, err
	}

	// The run stops through the inbox; the harness cancels only after the grace period.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	w.closers = append(w.closers, closer{close: func() error { cancel(); return nil }})
	// Cancel approval and goal preparation directly on interrupt.
	// The coordinator cannot read the inbox stop while waiting for them.
	approvals, stopApprovals := context.WithCancel(runCtx)
	w.closers = append(w.closers, closer{close: func() error { stopApprovals(); return nil }})

	toolRequest := req
	toolRequest.Model = model // include the provider default when no model was named
	registry, err := w.tools(ctx, runCtx, approvals, toolRequest, s.id)
	if err != nil {
		return nil, err
	}
	prefetch := newPrefetcher(approvals, registry, s.id, w.mcpRun.computer != nil, s.restored.Operations)
	registry = prefetch.wrap(registry)
	if s.prefix != nil {
		if err := s.prefix.renderActive(runCtx, registry); err != nil {
			return nil, err
		}
	}
	sw.discovery = w.mcpRun.search
	sw.permissions = w.permissionRequest(req)
	sw.images = w.e.pastedImages
	sw.stream, sw.text, sw.diag, sw.logger = w.emit, opts.Stream, w.l.Stderr, w.e.cfg.Logger
	sw.adaptive.steps = session.AdaptiveSteps(opts.AdaptiveEffort)
	if err := w.effortUpdates(ctx, sw, s, req); err != nil {
		return nil, err
	}
	advisor := w.advisorJobs(runCtx, sw, req, string(s.id))
	agentCalls := newAgentJobs(runCtx, w.e.cfg.Subagents, string(s.id))
	shellCalls := newShellJobs(runCtx, &w.e.shells, w.shellSession, string(s.id), filepath.Join(w.l.SessionsDir, "operations", string(s.id), "shells"))
	w.mcpRun.dispatched = opts.DesktopDispatched
	manager := operation.NewLocalOperationManager(runCtx, newMCPJobs(runCtx, w.e.cfg.MCP, w.mcpRun), agentCalls, shellCalls, newPatchJobs(runCtx), newQuestionJobs(runCtx), newGoalJobs(runCtx), advisor)
	operations := durableDispatch{Manager: w.commands.wrap(withPolicyOperations(manager, w.opAllowed)), log: s.log}
	comp, err := w.compactor(runCtx, s, sw, initialCompaction(opts, s.clearing), opts.CompactFocus)
	if err != nil {
		return nil, err
	}
	// A newer journaled marker can outlive a stale sidecar.
	comp.pendingClearID = cmp.Or(clearRequestID(s.clearID), opts.ClearID)
	// Every caller can reserve a batch. Only a session acknowledges
	// TurnStarted, so arm its wait before the observer writes that event.
	comp.afterTool.session = opts.Started != nil
	s.store.AddObserver(comp.recordAfterTool)
	prefetch.clearing = comp.clearing
	w.commands.attachDesktop(prefetch, comp, w.mode, opts.ScriptedDesktopFinished)
	w.closers = append(w.closers, closer{close: comp.stop})
	a, err := w.newAgent(runCtx, cancel, sw, s.restored, req.Effort, s.messages, s.early != nil)
	if err != nil {
		return nil, err
	}
	a.compactor, a.mode, a.stopApprovals = comp, w.mode, stopApprovals
	comp.source = replaySource{log: s.log, tools: registry, servers: w.e.cfg.taskServers(), desktopBridge: w.commands.computer != nil}
	a.prepare = w.liveInput(req)

	builder := &progressBuilder{Builder: newContextBuilder(registry, model, req)}
	wake := wakePolicy(w.e.cfg.WakeHold, w.e.cfg.MaxWait, w.e.cfg.Advisor.timeout(), w.e.cfg.Subagents)
	wake.Progress = builder.progress
	for _, t := range w.hostedTools(req.Provider, req.SessionID) {
		builder.AddTool(t)
	}
	obs := &observer{sessionID: s.id, out: w.l.Stdout, cancel: cancel, emit: w.emit, early: s.early}
	// The auto-reviewer learns which texts are the user's as the store
	// records them, before any request can carry them, and takes a request
	// as its view when the store records the response, before the
	// prefetcher starts its calls' decisions.
	// The run's first inputs were stored before the observer. Inputs the
	// transcript did not see stored (from before the session was reopened,
	// another process's run, a failed start) are never the user's: their
	// provenance is unknown (an older release, a subagent's parent model).
	view.resume(s.opened)
	view.seed(s.early, s.cuts.Hides)
	viewID := s.store.AddObserver(view.record)
	snapshotID := s.store.AddObserver(prefetch.snapshot)
	observerID := s.store.AddObserver(obs.observe)
	historyID := s.store.AddObserver(comp.history.record)
	deliveryID := s.store.AddObserver(agentCalls.observe)
	shellDeliveryID := s.store.AddObserver(shellCalls.observe)
	prefetchID := s.store.AddObserver(prefetch.observe) // after obs, which writes the response first
	coord := coordinator.New(coordinator.Dependencies{
		ToolHeartbeatInterval: toolHeartbeatInterval,
		SessionID:             s.id,
		Inbox:                 a.inputs,
		Restored:              s.restored,
		Recovery:              s.recovery(),
		UnrecordedCallError:   operation.ErrUnknownOutcome.Error(),
		RequestContext:        s.log.bindCursor,
		Sessions:              s.store,
		ContextBuilder:        builder,
		LLM:                   prefetch.holdDesktop(comp),
		Tools:                 registry,
		Operations:            operations,
		Wake:                  wake,
		EffortUpdate:          sw.effortUpdate,
		Continue:              w.continueWith(approvals, req, opts.Continue),
	})
	w.launch(runCtx, a, coord, obs, opts.Started, func() {
		s.store.RemoveObserver(prefetchID)
		s.store.RemoveObserver(shellDeliveryID)
		shellCalls.releaseWaits()
		s.store.RemoveObserver(deliveryID)
		agentCalls.releaseWaits()
		s.store.RemoveObserver(historyID)
		s.store.RemoveObserver(observerID)
		s.store.RemoveObserver(snapshotID)
		s.store.RemoveObserver(viewID)
	})

	return a, nil
}

// continueWith is the coordinator's Continue: the message the session
// keeps the run going with, as an inbox input (nil without one).
func (w *wiring) continueWith(interrupt context.Context, req core.Request, next func(context.Context) *engine.Continuation) func(context.Context) []inbox.Input {
	if next == nil {
		return nil
	}

	return func(ctx context.Context) []inbox.Input {
		if interrupt.Err() != nil {
			return nil
		}
		in := next(ctx)
		if in == nil {
			return nil
		}
		// Goal edits can introduce new skills even when context
		// preparation is off. Use the same worker as a live steer.
		// Only this coordinator can accept a completed draft.
		probe, cancel := context.WithCancel(ctx)
		defer cancel()
		ready := make(chan liveBatch, 1)
		go func() {
			ready <- w.liveInput(req)(probe, &in.Input, "")
		}()
		var batch liveBatch
		select {
		case batch = <-ready:
		case <-interrupt.Done():
			return nil
		case <-ctx.Done():
			return nil
		}
		if interrupt.Err() != nil || ctx.Err() != nil || !in.Accept() {
			return nil
		}
		messages := batch.messages
		if batch.commit != nil {
			messages = batch.commit()
		}
		inputs := make([]inbox.Input, 0, len(messages))
		for _, m := range messages {
			input, err := messageInput(m)
			if err != nil {
				return nil
			}
			inputs = append(inputs, input)
		}

		return inputs
	}
}

func initialCompaction(opts engine.Options, clearing bool) compaction.Trigger {
	if clearing {
		return compaction.TriggerClear
	}
	if opts.Compact {
		return compaction.TriggerManual
	}

	return ""
}

// Decode the compaction log once, before preparing this run's inputs.
func (w *wiring) compactions(ctx context.Context, id string, prefix *restoredPrefix) ([]compaction.Record, error) {
	// A projected history must be paired with the same summary.
	if prefix != nil {
		if prefix.key == "" {
			return nil, compaction.ErrMismatch
		}
		records, _, err := summaryRecords(w.l.SessionsDir, id, prefix.key)
		return records, err
	}
	log := compaction.OpenLog(w.l.SessionsDir, id)
	records, corrupt, err := log.Records()
	if err != nil {
		return nil, err
	}
	if corrupt > 0 && w.e.cfg.Logger != nil {
		w.e.cfg.Logger.WarnContext(ctx, "skipped unreadable lines in the compaction log",
			slog.String("path", log.Path()),
			slog.Int("lines", corrupt),
		)
	}

	return records, nil
}

// compactor wraps the switcher with the session's compactions and seeds the
// context in use from the session's last response. ctx is the run's: a
// compaction lives until the run ends.
func (w *wiring) compactor(ctx context.Context, s runStore, sw *switcher, first compaction.Trigger, focus string) (*compactor, error) {
	log := compaction.OpenLog(w.l.SessionsDir, string(s.id))
	// Preparation needed the decoded records at store open. Recheck
	// their digest after startup work, just before relying on the
	// projected history. A changed summary or a rewind invalidates it.
	if p := s.prefix; p != nil && (p.key == "" || p.key != summaryKey(w.l.SessionsDir, string(s.id))) {
		return nil, compaction.ErrMismatch
	}
	records := s.records
	var rec *compaction.Record
	if n := len(records); n > 0 {
		rec, records = &records[n-1], records[:n-1]
	}
	history := newToolHistory()
	// A restored shell can still return captured output. The bridge that
	// supplied it may already be gone, so assume it had desktop access.
	for _, op := range s.restored.Operations {
		if op.Type == operation.TypeShell {
			history.markScript(op.ID)
		}
	}
	used, reasoned, toolTokens, toolsKnown, err := lastUsage(ctx, s.store, s.id, history)
	if err != nil {
		return nil, err
	}
	if s.prefix != nil {
		for id, n := range s.prefix.Reasoned {
			if _, seen := reasoned[id]; !seen {
				reasoned[id] = n
			}
		}
	}
	emit := w.emit
	if emit == nil {
		emit = func(core.Event) {}
	}
	cfg := w.e.cfg
	before := func(ctx context.Context, t compaction.Trigger) error {
		if cfg.BeforeCompact == nil {
			return nil
		}

		return cfg.BeforeCompact(ctx, string(s.id), t)
	}

	history.seedBefore(s.early)
	history.workspace = w.l.Request.Workspace
	c := &compactor{
		history: history, clear: s.recoveredClear,
		ctx: ctx, next: sw, log: log, emit: emit, logger: cfg.Logger, before: before, remote: w.remoteCompaction(), window: cfg.ContextWindow, windows: w.e.models.Window, settings: cfg.Compaction,
		anchor: s.anchor(), record: rec, older: records, cuts: s.cuts, resetContext: s.resetContext, clearID: s.clearID, pending: first, focus: focus, used: used, reasoned: reasoned, toolTokens: toolTokens, toolsKnown: toolsKnown,
	}
	// PreCompact hooks may have side effects and must run before sending
	// any history. Keep those runs and children on the ordinary path.
	if w.subagent || isSubagent(string(s.id)) || cfg.BeforeCompact != nil {
		c.settings.Background = false
	}
	if desktop := w.mcpRun.computer; desktop != nil {
		c.forgetDesktop = desktop.ForgetObservation
	}
	if w.prepared != nil {
		c.boundary = s.boundary
		c.scopes = &w.prepared.pending
		c.prepared = w.prepared
		// Replay already counted retried notifications. Keep them in
		// early for delivery and handoff, and count only new inputs here.
		for _, item := range s.early[s.borrowed:] {
			c.recordLiveInput(s.id, item)
		}
		s.store.AddObserver(c.recordLiveInput)
	}

	return c, nil
}

// effortUpdates turns effort updates on for the run when they are on and
// the backend has not rejected them in the session (adaptive.go,
// effortfallback.go): each request then carries the session's first
// effort, so the session's runs share one prompt cache.
func (w *wiring) effortUpdates(ctx context.Context, sw *switcher, s runStore, req core.Request) error {
	if !w.e.cfg.EffortUpdates {
		return nil
	}
	dir := w.e.sessionsDir()
	if off, err := updatesRejected(dir, string(s.id)); err != nil || off {
		return err
	}
	items, err := allItems(ctx, s.store, s.id)
	if err != nil {
		return err
	}
	if p := s.prefix; p != nil {
		sw.adaptive.restoreRouting(&p.resumeData)
	}
	sw.base = cmp.Or(firstEffort(items), reasoningEffort(req.Effort))
	sw.updates = func(model string) bool { return w.e.models.EffortUpdates(req.Provider, model) }
	sw.offUpdates = func(e engine.EffortUpdatesOff) error { return saveUpdatesRejected(dir, string(s.id), e) }

	return nil
}

// remoteCompaction reports whether the run's compactions go to the
// provider: remote_compaction is on and the provider can.
func (w *wiring) remoteCompaction() bool {
	p, err := w.e.provider(w.l.Request.Provider)

	return err == nil && p.RemoteCompaction && w.e.cfg.Compaction.Remote
}

// newAgent opens the inbox and submits the initial settings and messages,
// unless openStore recorded them (recorded).
func (w *wiring) newAgent(ctx context.Context, cancel context.CancelFunc, sw *switcher, restored sessionstore.ResumeState, effort string, messages []core.UserInput, recorded bool) (*agent, error) {
	inputs, err := inbox.New(ctx, restored.ExternalInputIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to open the inbox: %w", err)
	}
	a := &agent{ctx: ctx, cancel: cancel, inputs: inputs, llm: sw, done: make(chan struct{})}
	if err := sw.setEffortMode(effort); err != nil {
		return nil, err
	}
	if !recorded {
		settings, err := w.openingSettings(effort)
		if err != nil {
			return nil, err
		}
		if err := a.submit(settings); err != nil {
			return nil, err
		}
		for _, m := range messages {
			if err := a.Send(m); err != nil {
				return nil, err
			}
		}
	}
	// Stop when idle, as the runner does: messages sent before the agent is
	// idle keep it running, so live input works until the run ends.
	if err := a.control(inbox.ControlMessage{Mode: inbox.StopWhenIdle}); err != nil {
		return nil, err
	}

	return a, nil
}

// newContextBuilder returns the builder with the model, the system prompt
// (uah's default base instructions when the request has none), and the registry's skills and tools.
func newContextBuilder(registry tool.Registry, model string, req core.Request) contextbuilder.Builder {
	builder := contextbuilder.NewBuilder(registry.Skills()...)
	builder.SetModel(llm.Model{ID: model, ReasoningEffort: reasoningEffort(req.Effort)})
	prompt := req.SystemPrompt
	if prompt == "" {
		prompt = instructions.DefaultPrompt
	}
	builder.SetSystemPrompt(prompt)
	for _, d := range registry.StaticDefinitions() {
		builder.AddTool(d.Tool)
	}

	return builder
}

// launch hands the closers to a goroutine that runs the coordinator, records
// the exit code, and then closes them and the output.
func (w *wiring) launch(ctx context.Context, a *agent, coord coordinator.Coordinator, obs *observer, started <-chan struct{}, detach func()) {
	closers := w.closers
	w.closers = nil
	go func() {
		if started != nil {
			select {
			case <-started:
			case <-ctx.Done():
			}
		}
		for _, it := range obs.early { // once the output is read
			obs.observe(obs.sessionID, it)
		}
		err := runCoordinator(ctx, coord)
		// An unused summary must not consume the stream drain timeout.
		a.compactor.cancelBackground()
		a.llm.settle(5 * time.Second) // a canceled request ends promptly
		detach()
		if (w.subagent || isSubagent(string(obs.sessionID))) && w.emit != nil {
			if facts := a.compactor.history.handoff(); len(facts) != 0 {
				w.emit(engine.ChildOutcomes{At: time.Now(), Outcomes: facts})
			}
		}
		if oerr := obs.err(); oerr != nil {
			err = oerr
		}
		w.finish(a, err, closers)
		w.e.runs.ended()
	}()
}

// finish records how the run ended, closes what it opened, and closes its
// output. A failure to save the session is reported as the run's error and
// fails a run that would have succeeded; an interrupted run keeps its code.
func (w *wiring) finish(a *agent, err error, closers []closer) {
	switch {
	case a.interrupted.Load():
		a.code = exitInterrupted
	case err != nil:
		w.fail(runError(err))
		a.code = 1
	}
	if serr := closeAll(closers); serr != nil {
		w.fail(serr)
		if a.code == 0 {
			a.code = 1
		}
	}
	_ = w.l.Stdout.Close()
	close(a.done)
}

// fail reports the run's error to the session and to stderr.
func (w *wiring) fail(err error) {
	writeError(w.l.Stdout, err)
	_, _ = fmt.Fprintf(w.l.Stderr, "embedded: %v\n", err)
}

// requestMessages returns the request's messages, or its prompt as one message.
func requestMessages(req core.Request) ([]core.UserInput, error) {
	if len(req.Messages) > 0 {
		return req.Messages, nil
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, errors.New("the request has no messages")
	}

	return []core.UserInput{{ID: uuid.NewString(), Text: req.Prompt}}, nil
}

// runCoordinator runs the coordinator and turns a panic into an error, so
// runner code cannot take down the TUI; the session file stays intact.
func runCoordinator(ctx context.Context, c coordinator.Coordinator) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the agent panicked: %v", p)
		}
	}()
	if err := c.Run(ctx); err != nil {
		if ctx.Err() != nil {
			return nil // stopped by cancellation
		}

		return fmt.Errorf("the coordinator stopped: %w", err)
	}

	return nil
}
