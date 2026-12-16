package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/viktordanov/uah/internal/approval"
)

// Computer holds one lazy, serial connection per run, including the
// plugin's current app and element IDs. It never retries input actions.
type Computer struct {
	sessionID, turnID string
	confirm           approval.Ask
	launch            func() (*computerLaunch, error)
	runtime           *computerLaunch
	lifetime          context.Context
	stop              context.CancelFunc
	usedApp           bool
	receivedResult    bool
	observed          observedApp
	observer          *ComputerCommand // nil for direct calls
	forget            atomic.Bool
	generation        atomic.Uint64
	consentMu         sync.Mutex
	pendingConsent    context.CancelFunc
	mu                sync.Mutex
	closed            bool
	client            *sdk.ClientSession
	active            atomic.Pointer[computerCall]
}

// One runtime budget covers startup and all the writes in an action.
// Elicitations run serially under the active call's lock.
type computerBudget struct {
	timer    *time.Timer
	deadline time.Time
}

func newComputerBudget(cancel context.CancelFunc) *computerBudget {
	const limit = 2 * time.Minute
	return &computerBudget{deadline: time.Now().Add(limit), timer: time.AfterFunc(limit, cancel)}
}

func (b *computerBudget) pause() func() {
	if b == nil || !b.timer.Stop() {
		return func() {}
	}
	left := time.Until(b.deadline)

	return func() { b.deadline = time.Now().Add(left); b.timer.Reset(left) }
}

type computerCall struct {
	budget      *computerBudget
	ctx         context.Context
	action      string
	prompt      approval.Prompt
	inputTarget observedApp
	mu          sync.Mutex
	approved    observedApp
	declined    bool
	withdrawn   bool
}

// Only an observation can establish the identity used to approve input.
// The name binds to the REPL handle; the ID and scopes come from the plugin.
type observedApp struct {
	name, display string
	hasTree       bool
	access        approval.ComputerAccess
}

func (a observedApp) prompt(p approval.Prompt) approval.Prompt {
	p.ComputerAccess = a.access
	action, _, _ := strings.Cut(p.Command, "\n")
	if a.display != "" && !strings.Contains(action, fmt.Sprintf("%q", a.display)) {
		p.Command = fmt.Sprintf("%q: %s", a.display, p.Command)
	}
	p.Justification = "App access allows reading and control. " + p.Justification
	if a.access.Warning != "" {
		p.Justification += fmt.Sprintf(" %q", a.access.Warning)
	}

	return p
}

func NewComputer(run context.Context, sessionID string, confirm approval.Ask, changeable func(string) bool) *Computer {
	lifetime, stop := context.WithCancel(run)
	return &Computer{
		sessionID: sessionID, turnID: uuid.NewString(), confirm: confirm,
		lifetime: lifetime, stop: stop,
		launch: func() (*computerLaunch, error) { return computerTransport(changeable) },
	}
}

// ForgetObservation is called when compaction replaces model history.
// Don't block a clear behind an approval. Keep the reset visible to
// pending writes until the next serialized call discards the old state.
func (c *Computer) ForgetObservation() {
	c.consentMu.Lock()
	defer c.consentMu.Unlock()
	c.forget.Store(true)
	c.generation.Add(1)
	if c.pendingConsent != nil {
		c.pendingConsent()
	}
}

func (c *Computer) Call(ctx context.Context, args json.RawMessage) (Result, error) {
	return c.CallWithDispatch(ctx, args, nil)
}

// CallWithDispatch signals the first successful action write to the plugin.
// A job ID or a connected client alone does not establish dispatch.
func (c *Computer) CallWithDispatch(ctx context.Context, args json.RawMessage, dispatched func()) (Result, error) {
	return c.CallAtGeneration(ctx, args, dispatched, c.Generation())
}

// Generation identifies the desktop context in which a decision starts.
func (c *Computer) Generation() uint64 { return c.generation.Load() }

// CallAtGeneration rejects work invalidated while waiting for hooks or dispatch.
func (c *Computer) CallAtGeneration(ctx context.Context, args json.RawMessage, dispatched func(), generation uint64) (Result, error) {
	return c.call(ctx, args, dispatched, generation, nil)
}

func (c *Computer) call(ctx context.Context, args json.RawMessage, dispatched func(), generation uint64, script *ComputerCommand) (Result, error) {
	if !c.mu.TryLock() {
		return Result{}, errors.New("computer use is busy; issue one action at a time")
	}
	defer c.mu.Unlock()
	if !c.beginAction(generation) {
		return Result{}, errors.New("desktop context changed before the action started; inspect the app again")
	}
	if c.closed || c.confirm == nil || ctx.Err() != nil || c.lifetime.Err() != nil {
		return Result{}, errors.New("computer use stopped; start a new run before trying again")
	}
	ctx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	stop := context.AfterFunc(c.lifetime, cancelCall) //nolint:contextcheck // the job and the enclosing run can each be canceled
	defer stop()
	var input computerInput
	call, steps, err := c.prepareCall(ctx, args, script, &input)
	if err != nil {
		return Result{}, err
	}
	budget := newComputerBudget(cancelCall)
	defer budget.timer.Stop()
	if err := c.connect(ctx); err != nil {
		return Result{}, err
	}
	c.usedApp = c.usedApp || input.App != ""
	if dispatched != nil {
		ctx = context.WithValue(ctx, computerDispatchKey{}, sync.OnceFunc(dispatched))
	}
	call.ctx, call.budget = ctx, budget
	var out Result
	for i, code := range steps {
		if ctx.Err() != nil || c.lifetime.Err() != nil || c.forget.Load() {
			c.observed = observedApp{}
			return Result{}, fmt.Errorf("desktop action stopped after %d writes; do not repeat it, inspect before continuing", i)
		}
		out, err = c.runStep(input, call, code)
		if err != nil || out.IsError {
			if !input.mayHaveWrittenText(i, err) {
				return out, err
			}
			c.observed = observedApp{}
			// Keep the warning on the last line: that is the error summary
			// in the transcript, even if the plugin returned a stack trace.
			note := fmt.Sprintf("Text may be partially entered; do not repeat it. Inspect before continuing (write %d of %d).", i+1, len(steps))
			if err != nil {
				return Result{}, fmt.Errorf("%w\n%s", err, note)
			}
			out.Text += "\n" + note

			return out, nil
		}
	}

	return out, nil
}

// Compare and consume the reset together. A delayed job must not consume
// a newer generation's reset, nor invalidate an observation from it.
func (c *Computer) beginAction(generation uint64) bool {
	c.consentMu.Lock()
	defer c.consentMu.Unlock()
	if generation != c.generation.Load() {
		return false
	}
	if c.forget.Swap(false) {
		c.observed = observedApp{}
	}

	return true
}

func (c *Computer) connect(ctx context.Context) error {
	if c.client != nil {
		return nil
	}

	launch, err := c.launch()
	if err != nil {
		return err
	}
	// Only runStep may retry a read. The SDK's inline input middleware
	// otherwise resends tools/call, including input actions.
	client := sdk.NewClient(implementation, &sdk.ClientOptions{
		ElicitationHandler: c.elicit,
		MultiRoundTrip:     &sdk.MultiRoundTripOptions{Disabled: true},
	})
	c.client, err = client.Connect(ctx, launch, &sdk.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		return fmt.Errorf("start Codex computer use: %w", err)
	}
	c.runtime = launch

	return nil
}

var (
	errComputerIdle = errors.New("Computer Use reset after inactivity. This step did not run; inspect the app again before sending input")
	errPendingForm  = errors.New("a prior desktop permission request is still pending; this step was not sent")
)

func (c *Computer) runStep(input computerInput, call *computerCall, code string) (Result, error) {
	out, err := c.attempt(input, call, code)
	if err != errComputerIdle || !input.readOnly() {
		return out, err
	}
	// The REPL lost its binding and diff baseline. Retry one read in
	// the original budget, with the same dispatch and list approval.
	if input.observes() {
		input.Diff = false
		_, code = input.observation()
	}
	if err := c.checkRead(call.ctx); err != nil {
		return Result{}, err
	}

	return c.attempt(input, call, code)
}

func (c *Computer) checkRead(ctx context.Context) error {
	if c.forget.Load() {
		return errors.New("desktop context changed during observation; inspect the app again")
	}
	if ctx.Err() != nil || c.lifetime.Err() != nil {
		return errors.New("desktop observation canceled")
	}

	return nil
}

// Each write or retry needs its own form, even within a single action.
func (c *Computer) attempt(input computerInput, action *computerCall, code string) (Result, error) {
	ctx, cancel := context.WithCancel(action.ctx)
	call := &computerCall{budget: action.budget, ctx: ctx, action: action.action, prompt: action.prompt, inputTarget: action.inputTarget}
	requests := c.runtime.requests.Load()
	if !c.runtime.beginAttempt(&c.active, call) {
		cancel()
		c.observed = observedApp{}
		return Result{}, errPendingForm
	}
	result, err := c.client.CallTool(call.ctx, &sdk.CallToolParams{
		Name: "js", Arguments: map[string]string{"code": code, "title": "Using the Mac"},
		Meta: c.metadata(),
	})
	// Retire the form before waiting on its lock. An RPC can fail while
	// elicit is still awaiting the user's answer with the budget paused.
	c.active.Store(nil)
	cancel()
	call.mu.Lock()
	app, declined, withdrawn := call.approved, call.declined, call.withdrawn
	call.mu.Unlock()
	if withdrawn {
		c.observed = observedApp{}
		if err != nil || !result.IsError || inlineInput(result) && inlineContent(result) {
			c.closed = true
			return Result{}, errors.New("desktop approval was withdrawn; discarded the result and stopped Computer Use for this run")
		}
		return Result{}, errors.New("desktop approval was withdrawn; discarded the result, inspect again before continuing")
	}
	if err == nil && inlineInput(result) {
		return Result{}, c.rejectInline(input, result, app, declined)
	}
	if err == nil && standaloneFailure(result) {
		if c.idleReset(result, requests, app, declined) {
			c.observed = observedApp{}
			c.receivedResult = false

			return Result{}, errComputerIdle
		}
		if message := computerStartupError(result.Content); message != "" && app.access.ID == "" && !declined {
			c.closed = true
			c.observed = observedApp{}

			return Result{IsError: true, Text: message}, nil
		}
	}
	// A transport failure can precede consent. Even its diagnostic
	// can contain a partial tree, so give local recovery instructions.
	unapproved := input.App != "" && app.access.ID == ""
	if err != nil {
		c.closed = true
		if input.readOnly() {
			return Result{}, errors.New("desktop observation failed and Computer Use stopped; start a new run before trying again")
		}
		if unapproved {
			return Result{}, errors.New("desktop action outcome unknown; do not repeat it. Computer Use stopped; start a new run")
		}

		return Result{}, fmt.Errorf("desktop action outcome unknown; do not repeat it: %w", err)
	}
	// Never convert plugin content (including the first policy) without access.
	if unapproved {
		return Result{}, c.unapprovedResult(input, result.IsError, declined)
	}

	return c.publish(action.ctx, input, app, result)
}

func (c *Computer) idleReset(result *sdk.CallToolResult, requests uint64, app observedApp, declined bool) bool {
	return app.access.ID == "" && !declined && c.runtime.requests.Load() == requests && computerIdleReset(result)
}

func inlineContent(result *sdk.CallToolResult) bool {
	return len(result.Content) != 0 || result.StructuredContent != nil
}

func (c *Computer) rejectInline(input computerInput, result *sdk.CallToolResult, app observedApp, declined bool) error {
	c.observed = observedApp{}
	if input.App == "" && inlineContent(result) {
		c.closed = true
		return errors.New("desktop plugin returned unexpected content while listing applications; discarded the result and stopped Computer Use for this run")
	}
	if (inlineContent(result) || !result.NeedsInput() && !result.IsError) && input.App != "" && app.access.ID == "" {
		return c.unapprovedResult(input, false, declined)
	}
	if declined {
		return c.unapprovedResult(input, true, true)
	}

	return errors.New("desktop plugin requested additional input; discarded the result, do not repeat the action")
}

func (c *Computer) unapprovedResult(input computerInput, failed, declined bool) error {
	if failed {
		if !declined {
			return errors.New("desktop plugin failed without a verified approval form; discarded the result, do not repeat the action")
		}

		return errors.New("desktop app access not approved; discarded the result, do not repeat the action")
	}
	c.closed = true
	c.observed = observedApp{}
	if declined {
		return errors.New("desktop app access not approved; discarded the result and stopped Computer Use for this run, do not repeat the action")
	}
	if input.observes() {
		return errors.New("desktop plugin returned app data without a verified approval form; discarded the result and stopped Computer Use for this run")
	}

	return errors.New("input may have run, do not repeat it; desktop plugin returned without a verified approval form. Computer Use stopped for this run")
}

func (a computerInput) readOnly() bool {
	return a.Action == actionListApps || a.observes()
}

// Only a known unexecuted first step rules out partial input.
func (a computerInput) mayHaveWrittenText(index int, err error) bool {
	if index == 0 && (err == errComputerIdle || err == errPendingForm) {
		return false
	}

	return a.Action == actionType || a.Action == actionPaste || a.Action == actionSet
}

func (a computerInput) observes() bool {
	return computerActions[a.Action].permission == readApp
}

// Inspect and screenshot resolve the app in the plugin. Input must have
// consent before the executable request leaves uah, even if a future
// plugin skips elicitation because it remembers an earlier decision.
func (c *Computer) authorize(ctx context.Context, input computerInput, call *computerCall) error {
	switch {
	case input.observes():
		// getApp may bind before a screenshot fails.
		c.observed = observedApp{}
		return nil
	case input.App == "":
		call.prompt.Justification = "Share the Mac application list. " + call.prompt.Justification
	case input.App != c.observed.name || c.observed.access.ID == "":
		return errors.New("inspect this app successfully in the current run before sending input")
	default:
		call.inputTarget = c.observed
		call.prompt = call.inputTarget.prompt(call.prompt)
	}
	approved := c.consent(ctx, call.prompt)
	if c.forget.Load() {
		return errors.New("desktop context changed during approval; inspect the app again")
	}
	if !approved {
		return errors.New("computer use not approved; stop and ask the user how to proceed")
	}

	return nil
}

func (c *Computer) consent(ctx context.Context, p approval.Prompt) bool {
	allowed, _ := c.askConsent(ctx, p)
	return allowed
}

func (c *Computer) askConsent(ctx context.Context, p approval.Prompt) (allowed, answered bool) {
	// Serialize registration with resets, but never hold the lock while
	// waiting for the user. Calls and their permission forms are serial.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.consentMu.Lock()
	if c.forget.Load() {
		c.consentMu.Unlock()
		return false, false
	}
	c.pendingConsent = cancel
	c.consentMu.Unlock()
	defer func() {
		c.consentMu.Lock()
		c.pendingConsent = nil
		c.consentMu.Unlock()
	}()
	answer := c.confirm(ctx, p)
	if ctx.Err() != nil || c.lifetime.Err() != nil {
		return false, false
	}

	allowed = answer == approval.Approve || answer == approval.ApproveAppSession && p.ComputerAccess.Session ||
		answer == approval.ApproveAppAlways && p.ComputerAccess.Always

	_, reason := answer.DeclineReason()

	return allowed, allowed || answer == approval.Decline || reason
}

func (c *Computer) metadata() sdk.Meta {
	return sdk.Meta{"x-codex-turn-metadata": map[string]string{"session_id": c.sessionID, "thread_id": c.sessionID, "turn_id": c.turnID}}
}

// Match only the packaged plugin's app permission form, never a generic
// confirmation, audio request, URL or form asking for user data.
func appPermission(action string, p *sdk.ElicitParams) approval.ComputerAccess {
	tool := computerActions[action].permission
	if tool == "" || p == nil || p.URL != "" || p.Mode != "form" || p.Meta["connector_id"] != "computer-use" ||
		p.Meta["codex_approval_kind"] != "mcp_tool_call" || p.Meta["tool_name"] != tool {
		return approval.ComputerAccess{}
	}
	schema, _ := p.RequestedSchema.(map[string]any)
	props, ok := schema["properties"].(map[string]any)
	if !ok || len(props) != 0 || schema["type"] != schemaObject || schema["required"] != nil {
		return approval.ComputerAccess{}
	}
	params, _ := p.Meta["tool_params"].(map[string]any)
	id, _ := params["app"].(string)
	if !approval.ValidComputerID(id) {
		return approval.ComputerAccess{}
	}
	persist, _ := p.Meta["persist"].([]any)

	return approval.ComputerAccess{ID: id, Session: slices.Contains(persist, any("session")), Always: slices.Contains(persist, any("always"))}
}

func (c *Computer) elicit(ctx context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
	decline := &sdk.ElicitResult{Action: "decline"}
	call := c.active.Load()
	if call == nil {
		return decline, nil
	}
	call.mu.Lock()
	defer call.mu.Unlock()
	app := appPermission(call.action, req.Params)
	if app.ID == "" || !c.current(ctx, call) || call.withdrawn || call.declined {
		return decline, nil
	}
	// A screenshot can request both the initial app state and the image.
	accept := &sdk.ElicitResult{Action: "accept", Content: map[string]any{}}
	app.Warning, _ = req.Params.Meta["subtitle"].(string)
	target := observedApp{access: app, display: appDisplay(req.Params.Meta)}
	if call.approved.access.ID != "" {
		if call.approved == target {
			return accept, nil
		}
		return decline, nil
	}
	promptCtx, cancel := context.WithCancel(call.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	if call.inputTarget.access.ID != "" {
		// Already approved before dispatch. Never transfer that answer
		// to a different app or a changed permission form.
		if app != call.inputTarget.access {
			return decline, nil
		}
	} else {
		resume := call.budget.pause()
		allowed, answered := c.askConsent(promptCtx, target.prompt(call.prompt)) //nolint:contextcheck // inherit RPC completion synchronously and SDK cancellation via AfterFunc
		resume()
		if !allowed {
			call.declined = answered && c.current(ctx, call)
			call.withdrawn = !call.declined
			return decline, nil
		}
	}
	// Only uah remembers grants. Sending _meta.persist makes the runtime
	// skip subsequent requests, bypassing hooks and mid-run revocation.
	if !c.current(ctx, call) {
		call.withdrawn = true
		return decline, nil
	}
	call.approved = target

	return accept, nil
}

// The plugin may ask again after dispatch, including once per write.
func (c *Computer) current(ctx context.Context, call *computerCall) bool {
	return c.lifetime.Err() == nil && ctx.Err() == nil && call.ctx.Err() == nil && c.active.Load() == call && !c.forget.Load()
}

// Show the resolved display name when the action uses an alias or bundle ID.
func appDisplay(meta sdk.Meta) string {
	display, _ := meta["tool_params_display"].([]any)
	if len(display) != 1 {
		return ""
	}
	field, _ := display[0].(map[string]any)
	name, _ := field["value"].(string)
	if field["name"] != "app" || len(name) > 160 {
		return ""
	}

	return name
}

func (c *Computer) Close() error {
	event := "Stop"
	if c.lifetime.Err() != nil {
		event = "Interrupt"
	}
	// A canceled job may still be awaiting an action or an approval while
	// holding mu. Cancel it before waiting, then clean up independently.
	c.stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.client == nil {
		return nil
	}
	cleanup := context.WithoutCancel(c.lifetime)
	ctx, cancel := context.WithTimeout(cleanup, 2*time.Second)
	defer cancel()
	result, err := c.client.CallTool(ctx, &sdk.CallToolParams{Name: "turn_ended", Meta: c.metadata(), Arguments: map[string]string{
		"session_id": c.sessionID, "turn_id": c.turnID, "hook_event_name": event,
	}})
	if err == nil && (result.IsError || inlineInput(result)) {
		err = errors.New("desktop plugin rejected turn cleanup")
	}
	// On macOS, closing the REPL does not end the separate native app
	// session. Notify it even when the plugin failed or disconnected.
	if c.usedApp {
		releaseCtx, stop := context.WithTimeout(cleanup, 3*time.Second)
		defer stop()
		if releaseErr := c.runtime.release(releaseCtx, c.sessionID, c.turnID); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("native computer use cleanup: %w", releaseErr))
		}
	}
	// The private group can be terminated after both
	// notifications succeeded. That isn't a failure to release the app.
	_ = c.client.Close()
	c.client = nil

	return err
}
