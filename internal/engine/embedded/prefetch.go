package embedded

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

// The coordinator translates the calls of a model response one at a time
// on its event loop, and a call that needs a decision waits there for it:
// PreToolUse hooks, the auto-reviewer's model call, PermissionRequest
// hooks, or the user. So once a response is in the session, the decisions
// of all its calls start together, each on its own goroutine, and the
// coordinator's Translate of a call takes the decision its goroutine
// reached; only the rest, which needs no I/O, runs on the loop. N
// escalations then take as long as the slowest review, not the sum. See
// docs/design/agent-tuning.md.

// gatedTranslator is a translator whose Translate waits for a decision
// before it submits anything. decide makes the decision under ctx and
// returns the rest of Translate.
type gatedTranslator interface {
	tool.Translator
	decide(ctx context.Context, call llm.ToolCall) submit
}

// submit is the rest of a gated call's Translate: it submits the call's
// operation, or returns its error, without I/O.
type submit func(tool.Context) tool.CallStatus

// refuse is a submit that only returns the status.
func refuse(status tool.CallStatus) submit {
	return func(tool.Context) tool.CallStatus { return status }
}

// prefetcher starts the decisions of each stored response's calls and
// hands them to the coordinator's Translate.
type prefetcher struct {
	// ctx bounds the decisions: the run's, ended early by an interrupt.
	ctx context.Context
	// registry resolves the calls, hooks included.
	registry  tool.Registry
	sessionID session.ID
	// note, when set, records a response's calls for the auto-reviewer
	// before the decisions start.
	note     func([]llm.ToolCall)
	clearing func() bool

	mu               sync.Mutex
	pending          map[string]*decision
	running          map[operation.ID]bool // value is true for a desktop operation
	desktopCount     int
	scriptCount      int
	scriptsDone      chan struct{}
	scriptEnded      time.Time
	scriptAtRequest  bool
	busyAtRequest    bool
	desktopAtRequest bool
	steered          bool
	steerAtRequest   bool
	holdRequest      bool
}

// decision is a call's decision in progress; rest is set once done closes.
type decision struct {
	call   llm.ToolCall
	cancel context.CancelFunc
	done   chan struct{}
	rest   submit
}

func newPrefetcher(ctx context.Context, registry tool.Registry, sessionID session.ID, desktop bool, restored []operation.Operation, note func([]llm.ToolCall)) *prefetcher {
	p := &prefetcher{ctx: ctx, registry: registry, sessionID: sessionID, note: note, pending: map[string]*decision{}}
	// The coordinator also resumes jobs from the previous run. A pending
	// job may finish before the first response but after its request.
	if desktop {
		p.running = make(map[operation.ID]bool)
		p.track(restored)
	}

	return p
}

func (p *prefetcher) track(ops []operation.Operation) {
	for _, op := range ops {
		isDesktop, known := p.running[op.ID]
		if terminal(op.Status) {
			if isDesktop {
				p.desktopCount--
			}
			delete(p.running, op.ID)
		} else if !known {
			isDesktop = desktopOperation(op)
			if isDesktop {
				p.desktopCount++
			}
			p.running[op.ID] = isDesktop
		}
	}
}

func desktopOperation(op operation.Operation) bool {
	if op.Type != operation.TypeRemoteJob {
		return false
	}
	state, err := operation.DecodeRemoteJobState(op)
	if err != nil || state.Plan.Type != mcpPlanType {
		return false
	}
	var plan mcpPlan

	return json.Unmarshal(state.Plan.Data, &plan) == nil && plan.Op == mcp.ComputerTool
}

// observe starts the decisions when the coordinator stores a model
// response, just before it translates the response's calls.
func (p *prefetcher) observe(id session.ID, item sessionstore.Item) {
	if id != p.sessionID || (p.running == nil && item.Kind != sessionstore.ItemModelResponse) {
		return
	}
	if in, ok := item.Data.(inbox.Input); ok && in.Kind == inbox.InputExternal {
		p.mu.Lock()
		p.steered = true
		p.mu.Unlock()
		return
	}
	// A command finishing during inference is still absent from the
	// response's context. Save this snapshot before starting the model.
	if item.Kind == sessionstore.ItemTurn {
		p.mu.Lock()
		p.busyAtRequest = len(p.running) != 0
		p.desktopAtRequest = p.desktopCount != 0
		// A completion can rebuild the request in the gap between two
		// actions. Keep the original quiet period across that rebuild.
		p.scriptAtRequest = p.scriptCount != 0 || (p.busyAtRequest && time.Since(p.scriptEnded) < scriptQuiet)
		p.holdRequest = (p.desktopAtRequest || p.scriptAtRequest) && !p.steered
		p.steerAtRequest = p.steered
		p.steered = false
		p.mu.Unlock()

		return
	}
	// Steering can start a response before the preceding tools finish.
	// A deadline on any such job can wake the entire turn, including a
	// desktop question. Use the same operation snapshots as the coordinator.
	if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
		p.mu.Lock()
		p.track(status.Operations)
		p.mu.Unlock()

		return
	}
	r, ok := item.Data.(sessionstore.ModelResponse)
	if !ok {
		return
	}
	var calls []llm.ToolCall
	for _, out := range r.Response.Output {
		if call, ok := out.Data.(llm.ToolCall); ok && out.Type == llm.ItemToolCall {
			calls = append(calls, call)
		}
	}
	p.start(calls)
}

// A foreground command can enter desktop consent after Bash's wake
// deadline was scheduled. Unlike a direct desktop job, finishing the
// action does not itself wake the model: the shell can keep running.
func (p *prefetcher) beginScriptAction() func() {
	if p == nil {
		return func() {}
	}
	p.mu.Lock()
	if p.scriptCount == 0 {
		p.scriptsDone = make(chan struct{})
	}
	p.scriptCount++
	p.desktopCount++
	p.mu.Unlock()

	return func() {
		p.mu.Lock()
		p.desktopCount--
		p.scriptCount--
		if p.scriptCount == 0 {
			close(p.scriptsDone)
			p.scriptsDone = nil
			p.scriptEnded = time.Now()
		}
		p.mu.Unlock()
	}
}

const scriptQuiet = 300 * time.Millisecond

type scriptGateKey struct{}

// A script may start during compaction or a turn barrier. Hold the same
// lock as beginScriptAction through the claim, in the order already used
// by start (prefetcher, then compactor). Waiting for consent releases
// both locks and requires a fresh policy check before admission.
func lockScriptAdmission(ctx context.Context) (unlock func(), recheck bool, err error) {
	p, _ := ctx.Value(scriptGateKey{}).(*prefetcher)
	if p == nil {
		return func() {}, false, nil
	}
	p.mu.Lock()
	if currentProgress(ctx).superseded(p.steerAtRequest) {
		return p.mu.Unlock, false, errDesktopHeld
	}
	if p.steerAtRequest || p.scriptCount == 0 {
		return p.mu.Unlock, false, nil
	}
	p.mu.Unlock()
	hold, err := p.waitForScripts(ctx)
	if err != nil {
		return func() {}, false, err
	}
	if hold {
		if r := currentProgress(ctx); r != nil {
			r.skipped.Store(true)
		}
		return func() {}, false, errDesktopHeld
	}

	// Recheck policy after waiting for the script to finish.
	return func() {}, true, nil
}

// A script can keep running after an action. Deliver an expired deadline
// immediately when the action ends. For other follow-ups, group adjacent
// actions so a refusal doesn't trigger another request between each pair.
func (p *prefetcher) waitForScripts(ctx context.Context) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A shell can start its first action between ItemTurn and Respond.
	// Only explicit steering can interrupt that newly pending consent.
	if p.steerAtRequest || (!p.scriptAtRequest && p.scriptCount == 0) {
		return p.holdRequest, ctx.Err()
	}
	request := currentProgress(ctx)
	var changed <-chan struct{}
	if request != nil {
		changed = request.changed
	}
	for ctx.Err() == nil {
		select {
		case <-changed:
			// A new input is already queued. Finish the stale turn
			// locally, retaining any undelivered deadlines for the rebuild.
			request.skipped.Store(true)
			return true, ctx.Err()
		default:
		}
		var ready <-chan time.Time
		done := p.scriptsDone
		if done == nil {
			remaining := scriptQuiet - time.Since(p.scriptEnded)
			if remaining <= 0 || (request != nil && len(request.deadlines) != 0) {
				break
			}
			ready = time.After(remaining)
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		case <-done:
		case <-ready:
		}
		p.mu.Lock()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	p.desktopAtRequest = p.desktopCount != 0

	return p.desktopAtRequest || len(p.running) == 0, nil
}

// A steer breaks the coordinator's hold. A refused competing call then
// schedules an automatic follow-up. Complete that empty turn locally:
// desktop completion supplies a new input and a fresh request with the
// actual result. A new steer can also wake the model at any time.
func (p *prefetcher) holdDesktop(next *compactor) llm.Adapter {
	if p.running == nil {
		return next
	}

	return adapterFunc(func(ctx context.Context, req llm.Request, opts llm.RequestOptions) (llm.Response, error) {
		hold, err := p.waitForScripts(ctx)
		if err != nil {
			return llm.Response{}, err
		}
		if hold {
			// Recovery treats an answered turn after a reset marker as
			// evidence that the reset took effect. Commit that cut even
			// when no model request is needed for this turn.
			if next.clearing() {
				if _, err := next.awaitCompaction(ctx, req, opts); err != nil {
					return llm.Response{}, err
				}
			}

			return llm.Response{Stop: llm.StopComplete}, nil
		}

		return next.Respond(context.WithValue(ctx, scriptGateKey{}, p), req, opts)
	})
}

// start drops the decisions no Translate took, which belong to an earlier
// response, and starts one for each gated call.
func (p *prefetcher) start(calls []llm.ToolCall) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, d := range p.pending {
		d.cancel()
		delete(p.pending, id)
	}
	if len(calls) > 0 && p.note != nil {
		p.note(calls)
	}
	// A steer can arrive during desktop consent. No competing call
	// may start a hook or run from a request missing the desktop result.
	if p.desktopAtRequest || p.desktopCount != 0 {
		return
	}
	// Desktop calls must run alone. A sibling job can wake the model
	// before consent or race an input action. Reject just the desktop
	// calls before prefetch starts any hooks for them.
	for _, call := range calls {
		desktop := p.running != nil && call.Name == mcp.ComputerTool
		if desktop && (len(calls) > 1 || p.busyAtRequest || len(p.running) > 0) {
			continue
		}
		t, ok := p.registry.Resolve(call.Name)
		// Check after Resolve captures the generation. A clear before
		// this point blocks even the hook; a later one invalidates the job.
		if desktop && p.clearing != nil && p.clearing() {
			continue
		}
		g, gated := t.(gatedTranslator)
		if !ok || !gated {
			continue
		}
		ctx, cancel := context.WithCancel(p.ctx)
		d := &decision{call: call, cancel: cancel, done: make(chan struct{})}
		p.pending[call.CallID] = d
		go d.decide(ctx, g)
	}
}

// decide makes the call's decision. A panic refuses the call rather than
// take down the TUI, as runCoordinator's recover does for the loop.
func (d *decision) decide(ctx context.Context, g gatedTranslator) {
	defer close(d.done)
	defer func() {
		if v := recover(); v != nil {
			d.rest = refuse(tool.ErrorStatus(fmt.Sprintf("the approval of this call failed: %v", v), 0))
		}
	}()
	d.rest = g.decide(ctx, d.call)
}

// take returns the decision started for the call, unless none was or the
// call differs from the one it decides.
func (p *prefetcher) take(call llm.ToolCall) (*decision, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.pending[call.CallID]
	if !ok {
		return nil, false
	}
	delete(p.pending, call.CallID)
	if d.call != call {
		d.cancel()

		return nil, false
	}

	return d, true
}

// wrap returns the registry the coordinator runs: each gated translator
// takes its call's decision when one was started.
func (p *prefetcher) wrap(r tool.Registry) tool.Registry { return prefetchRegistry{Registry: r, p: p} }

type prefetchRegistry struct {
	tool.Registry

	p *prefetcher
}

func (r prefetchRegistry) Resolve(name string) (tool.Translator, bool) {
	t, ok := r.Registry.Resolve(name)
	// Cover ungated translators and the fallback for restored calls too.
	// Preserve the original translator for reading existing results.
	if ok && r.p.running != nil {
		r.p.mu.Lock()
		blocked := r.p.desktopAtRequest || r.p.desktopCount != 0
		r.p.mu.Unlock()
		if blocked {
			return desktopBusyRefusal{t}, true
		}
	}
	if g, gated := t.(gatedTranslator); ok && gated {
		return prefetched{gatedTranslator: g, p: r.p}, true
	}

	return t, ok
}

type desktopBusyRefusal struct{ tool.Translator }

func (desktopBusyRefusal) Translate(tool.Context, llm.ToolCall) tool.CallStatus {
	// ToolFinished shortens details to 160 runes. Omit the variable
	// tool name so the session always sees the refusal marker.
	return tool.ErrorStatus("Wait for the pending desktop action to finish; until then "+toolpolicy.Refused, 0)
}

// prefetched waits for the call's decision, or decides it now when none
// was started, except for a patch without evidence of a current request.
type prefetched struct {
	gatedTranslator

	p *prefetcher
}

func (t prefetched) Translate(ctx tool.Context, call llm.ToolCall) tool.CallStatus {
	d, ok := t.p.take(call)
	if !ok {
		// Only an exact decision from this run's response observer ties a
		// patch to its model input. A restored call predates the new host
		// prompt. Stop before hooks or approvals can act on its behalf.
		if call.Name == patch.ToolName {
			return tool.ErrorStatus("apply_patch paused. Check the current files and instructions before submitting a fresh patch. The earlier call has no matching decision in this run.", 0)
		}
		if t.p.running != nil && call.Name == mcp.ComputerTool {
			return tool.ErrorStatus("No desktop action was sent. Wait for earlier tools to finish, then submit one desktop action per response with no other tool calls.", 0)
		}

		return t.gatedTranslator.Translate(ctx, call)
	}
	<-d.done
	d.cancel()

	return d.rest(ctx)
}
