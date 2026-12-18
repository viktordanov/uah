package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// maxAutoFailures stops automatic compaction for the rest of a run after
// this many failed attempts in a row, so a failing summary call is not
// repeated before every model request.
const maxAutoFailures = 3

// stillFullPercent is how full of the automatic limit the context may be,
// as the first response after an automatic compaction reports it, before
// automatic compaction stops for the run: compacting again would free
// almost nothing, and the session would compact after every command. The
// estimate stillFull checks cannot see a remote compaction's item, so only
// this response's count tells.
const stillFullPercent = 95

// compactor is the llm.Adapter the coordinator calls, in front of the
// switcher. It rewrites every request with the session's latest compaction,
// and compacts first when /compact asked for it or the context in use
// reached the automatic limit. The runner's context builder keeps the full
// history; only what goes to the model changes.
//
// A compaction runs as a job under the run's context, not the request's:
// the coordinator cancels a model request when a message arrives, and the
// next request waits for the same job instead of starting over. An
// interrupt or the run's end cancels the job.
type compactor struct {
	ctx    context.Context
	next   *switcher
	log    compaction.Log
	source replaySource
	anchor *resumeAnchor
	// resetContext is set for clears that cannot produce a new baseline.
	resetContext func() string
	// forgetDesktop invalidates app state from discarded tool results.
	forgetDesktop func()
	// markDiscarded tells the auto-reviewer's transcript that a clear
	// discarded context, so desktop scripts go to the user from then on.
	markDiscarded func()
	clearID       string // startup baseline, superseded by a live clear
	emit          func(core.Event)
	// logger gets a line per compaction with its stats (nil: none).
	logger *slog.Logger
	// strategy decides what each compaction does; compaction.Automatic
	// when nil.
	strategy compaction.Strategy
	// history aligns typed operation results with the raw request.
	history  *toolHistory
	prepared *preparedState
	// remote compacts into the provider's encrypted item (compactremote.go).
	remote bool
	// before runs as each compaction starts; an error cancels it. It is where
	// a PreCompact hook attaches.
	before func(context.Context, compaction.Trigger) error
	window int64 // the configured window; 0 uses the model catalog
	// windows finds a model's window in the model catalog.
	windows compaction.WindowLookup
	// settings are the automatic limit, the summary model and prompt, and
	// the cap on kept user messages.
	settings compaction.Settings

	mu     sync.Mutex
	record *compaction.Record
	// older are the saved compactions before record, oldest first, and cuts
	// the session's rewinds: a rewind can leave record stale (settleLocked).
	older   []compaction.Record
	cuts    compaction.Cuts
	settled bool
	// stale is set when the record does not match the history, which then
	// goes out in full or compacts again; reported is set once that was
	// reported (reportStale).
	stale    bool
	reported bool
	// pending is the compaction asked for, "" when none: manual (/compact)
	// or clear (/clear), which wins over manual. focus is what a /compact
	// asked the summary to focus on.
	pending        compaction.Trigger
	pendingClearID string // session request without a prepared marker
	clearErr       error  // never send old history after an unsuccessful clear
	focus          string
	boundary       clearBoundary
	scopes         *pendingScopes
	clear          *liveClear
	afterTool      afterToolDelivery
	used           int64 // the last response's total tokens; 0 when unknown
	usedSearch     bool  // whether that total included discovery instead of direct definitions
	// reasoned are the reasoning tokens behind the session's reasoning
	// items, from its responses, for the estimates (compaction.Estimator).
	reasoned compaction.Reasoned
	// toolTokens is what the last response reported for its tools, and
	// toolKey those tools (toolsKey; "" for a response read back on resume,
	// whose tools the session file does not keep: taken as the same).
	toolTokens                    int64
	toolKey                       string
	toolsKnown                    bool
	job                           *compactionJob
	background                    *backgroundSummary
	responded, attempted, stopped bool
	// autoFailures counts failed automatic compactions in a row.
	autoFailures int
	// measureAuto is set after an automatic compaction until the next
	// response reports what it left (afterAuto); autoTail is the estimate of
	// that request's items the compaction left uncovered, which the
	// response counts too.
	// autoPrefix counts the retained items after projection, including the
	// system message. A late result may already be coverable on the next turn.
	autoPrefix  int
	measureAuto bool
	autoTail    int64
	// failed is the last compaction's error in this run, nil after one
	// that succeeded (overflow).
	failed error
}

type compactionJob struct {
	// recheck is a wait on preparation only. Re-evaluate the live request
	// before starting the actual compaction or adopting anything.
	recheck  bool
	clearing bool
	clear    *liveClear
	done     chan struct{}
	cancel   context.CancelFunc
	// interrupted is set before done closes: the request that waited must
	// not go out, since the run is stopping.
	interrupted bool
}

// errTooLarge stops a request estimated to be over the window after a
// failed compaction: the provider would only refuse it, on every retry.
var errTooLarge = errors.New("the context does not fit the model's window")

// requestCompaction compacts (or clears) before the next model request;
// focus is what the summary should focus on (manual only).
func (c *compactor) requestCompaction(t compaction.Trigger, focus, clearID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancelBackgroundLocked()
	if t == compaction.TriggerClear {
		c.acceptClear()
	}
	if t == compaction.TriggerClear || c.pending != compaction.TriggerClear {
		c.pending, c.focus, c.pendingClearID = t, focus, clearID
	}
}

// A response that arrives with a clear pending was requested before
// the reset: claimResponse cannot start a new request until it finishes.
func (c *compactor) clearing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.clearingLocked() || c.clearErr != nil
}

// A live clear can wait indefinitely for the very desktop action it
// invalidates. Stop pending consent and later writes at acceptance.
func (c *compactor) invalidateDesktop() {
	if c.forgetDesktop != nil {
		c.forgetDesktop()
	}
}

// A clear discards the context when it is accepted, not when its job
// runs: messages sent after /clear belong to the new context. Desktop
// state goes with the old one, and the auto-reviewer, whose transcript
// still holds the old context, no longer decides desktop scripts.
func (c *compactor) acceptClear() {
	c.invalidateDesktop()
	if c.markDiscarded != nil {
		c.markDiscarded()
	}
}

// interrupt cancels a compaction in progress.
func (c *compactor) interrupt() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = true
	c.cancelBackgroundLocked()
	if c.job != nil {
		c.job.cancel()
	}
}

// stop cancels a compaction in progress and waits for it, so none outlives
// the run.
func (c *compactor) stop() error {
	c.mu.Lock()
	c.stopped = true
	c.cancelBackgroundLocked()
	background := c.background
	c.background = nil
	job := c.job
	c.mu.Unlock()
	if job != nil {
		job.cancel()
		<-job.done
	}
	if background != nil {
		<-background.done
	}

	return nil
}

func (c *compactor) Respond(ctx context.Context, req llm.Request, opts llm.RequestOptions) (llm.Response, error) {
	ctx, req, view, err := c.beginResponse(ctx, req, opts)
	if err != nil {
		return llm.Response{}, err
	}
	defer c.endResponse(ctx)
	if d := c.next.discovery; d != nil {
		// Attribute the provider count to the actual tool set after a live switch.
		req.Tools = d.forModel(req.Tools, c.next.currentModel())
	}
	resp, err := c.next.Respond(c.withItem(ctx), req, opts)
	if err == nil {
		c.mu.Lock()
		c.used = resp.Usage.InputTokens + resp.Usage.OutputTokens
		c.usedSearch = c.next.discovery != nil && offersSearch(req.Tools)
		c.responded = true
		c.reasonedLocked().Add(resp.Output, resp.Usage)
		if n, ok := compaction.ReportedToolTokens(resp.Usage); ok {
			c.toolTokens, c.toolKey, c.toolsKnown = n, toolsKey(req.Tools), true
		}
		if c.measureAuto && c.record != nil {
			// Include results and steers that joined a running job. Counting
			// this request's coverable prefix would lose a late result.
			c.autoTail = pendingTokens(view, c.autoPrefix)
		}
		stopped := c.afterAutoLocked(resp.Usage.InputTokens)
		c.mu.Unlock()
		if stopped != nil {
			c.emit(*stopped)
		}
	}

	return resp, err
}

// afterAutoLocked checks, on the first response after an automatic
// compaction, the context it left, the input that response reports (its
// own output is new, for the next compaction to cover): still at
// stillFullPercent of the automatic limit or more, it stops automatic
// compaction for the run and returns the event that says so. A response
// with no usage ends the check too, as a later one measures more than the
// compaction left. It holds c.mu.
func (c *compactor) afterAutoLocked(input int64) *engine.AutoCompactionStopped {
	if !c.measureAuto {
		return nil
	}
	c.measureAuto = false
	limit := c.autoLimit()
	kept := input - c.autoTail // the uncovered tail, such as a pending skill, the next compaction can cover
	if input == 0 || limit == 0 || kept*100 < limit*stillFullPercent {
		return nil
	}
	c.autoFailures = maxAutoFailures

	return &engine.AutoCompactionStopped{At: time.Now(), Tokens: input, Limit: limit}
}

// startOrJoinLocked returns the job in progress, or a new one when a
// compaction is due. A reserved clear's developer inputs are recorded.
func (c *compactor) startOrJoinLocked(req llm.Request, opts llm.RequestOptions, boundary toolBoundary, cursor localfile.Cursor) *compactionJob {
	if c.job != nil {
		return c.job
	}
	trigger, used, ok := c.dueLocked(req.Input, req.Tools)
	if !ok {
		c.prepareLocked(req, opts, boundary, used)
		return nil
	}
	background, wait := c.takeBackgroundLocked(trigger, req, boundary)
	if wait != nil {
		return wait
	}
	focus := c.focus
	c.pending, c.focus = "", ""
	ctx, cancel := context.WithCancel(c.ctx)
	job := &compactionJob{
		done: make(chan struct{}), cancel: cancel, clear: c.clear,
		clearing: trigger == compaction.TriggerClear,
	}
	clearID := c.pendingClearID
	c.job, c.clear, c.pendingClearID = job, nil, ""
	go c.run(ctx, job, req, opts, compactionAsk{trigger: trigger, focus: focus, used: used, clear: job.clear, clearID: clearID, boundary: boundary, cursor: cursor, history: c.history, candidate: background})

	return job
}

// dueLocked reports whether to compact before this request, why, and the
// context in use. Automatic compaction needs something new to summarize, so
// a history that stays large after compacting does not compact on every
// request. It holds c.mu.
func (c *compactor) dueLocked(input []llm.Item, tools []llm.Tool) (compaction.Trigger, int64, bool) {
	input = c.expandLocked(input)
	c.settleLocked(input)
	covered, view, last := 0, input, c.used
	if c.record != nil && !c.stale {
		prior := c.record
		if out, n, err := c.projectLocked(input); err == nil {
			if prior != c.record {
				// Usage measured before the restored results is stale.
				last = 0
			}
			covered, view = n, out
		} else {
			c.stale = true
		}
	}
	if c.stale {
		if c.blockStaleClearLocked() && c.pending != compaction.TriggerClear {
			return "", 0, false
		}
		// The full history goes out, and the last response measured the
		// compacted one: estimate it, so a history over the limit compacts
		// again instead of overflowing the window.
		last = 0
	}
	used := c.inUseLocked(compaction.ProjectGoalSkills(view), tools, last)
	if c.pending != "" {
		return c.pending, used, true
	}
	limit := c.autoLimit()
	if limit == 0 || c.autoFailures >= maxAutoFailures || used < limit && !c.settings.Background {
		return "", 0, false
	}
	if compaction.Coverable(input) <= covered {
		return "", 0, false
	}
	if used < limit {
		return "", used, false
	}

	return compaction.TriggerAuto, used, true
}

// compactionAsk is one compaction to run: why, the user's focus for a
// /compact, and the context in use when it was due.
type compactionAsk struct {
	prepare   bool
	candidate *backgroundSummary
	cursor    localfile.Cursor
	history   *toolHistory
	boundary  toolBoundary
	clear     *liveClear
	clearID   string
	trigger   compaction.Trigger
	focus     string
	used      int64
}

// A provider total already includes its tool definitions. Recount after
// switching between search and direct tools, even without token attribution.
// On resume we don't know which catalog the last response saw.
func (c *compactor) inUseLocked(view []llm.Item, tools []llm.Tool, last int64) int64 {
	est, offered := c.estimateToolsLocked(tools, true)
	if c.next.discovery != nil {
		if !c.responded || c.usedSearch != offersSearch(offered) {
			last = 0
		}
		view = llm.InputForTools(view, offered)
	} else if !c.responded && offersMCP(offered) {
		// A direct start has no discovery object, even if the previous
		// model offered search. Recount the actual schemas. When nothing
		// was filtered, keep a larger measured total as a lower bound.
		direct := llm.InputForTools(view, offered)
		if len(direct) == len(view) && last > 0 {
			return max(est.Request(direct), est.InUse(view, last))
		}
		view, last = direct, 0
	}

	return est.InUse(view, last)
}

// estimatorLocked estimates requests to the current model that offer
// tools, with the reasoning tokens of the session's responses, and the
// tokens the last response reported for the same tools (else the tools'
// estimate). It holds c.mu.
func (c *compactor) estimatorLocked(tools []llm.Tool) compaction.Estimator {
	est, _ := c.estimateToolsLocked(tools, true)

	return est
}

// A resumed response's attribution without a tool key can guide
// compaction, but cannot establish the size of the final Bash schema.
func (c *compactor) estimateToolsLocked(tools []llm.Tool, allowUnkeyed bool) (compaction.Estimator, []llm.Tool) {
	est := compaction.Estimator{Model: c.next.currentModel(), Reasoned: c.reasoned}
	if d := c.next.discovery; d != nil {
		tools = d.forModel(tools, est.Model)
		allowUnkeyed = false // an older turn may have offered a very different catalog
	}
	if c.toolsKnown && (c.toolKey != "" && c.toolKey == toolsKey(tools) ||
		c.toolKey == "" && allowUnkeyed && !offersMCP(tools)) {
		est.Tools = c.toolTokens
	} else {
		est.Tools = compaction.ToolTokens(tools)
	}

	return est, tools
}

// toolsKey identifies a request's tool definitions.
func toolsKey(tools []llm.Tool) string {
	b, err := json.Marshal(tools)
	if err != nil {
		return "?"
	}
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:8])
}

// reasonedLocked is c.reasoned, made when there is none. It holds c.mu.
func (c *compactor) reasonedLocked() compaction.Reasoned {
	if c.reasoned == nil {
		c.reasoned = compaction.Reasoned{}
	}

	return c.reasoned
}

// autoLimit is the tokens in use at which automatic compaction starts for
// the current model; 0 means never.
func (c *compactor) autoLimit() int64 {
	return c.settings.Limit(compaction.ContextWindow(c.next.currentModel(), c.window, c.windows))
}

// apply rewrites the input with the latest compaction. A history that does
// not match it (a session file changed outside uah) goes out in full, or
// compacts again when it is over the limit (dueLocked), and the mismatch is
// reported once.
func (c *compactor) apply(input []llm.Item) []llm.Item {
	out, _ := c.applied(input)

	return out
}

// applyPinned is apply, with the effort the compaction pins the request
// to in ctx (withEffortPin): the effort the covered history last set with
// an update, which the compaction drops (adaptive.go).
func (c *compactor) applyPinned(ctx context.Context, input []llm.Item) (context.Context, []llm.Item) {
	out, covered := c.applied(input)
	if effort := compaction.Configured(covered); effort != "" {
		ctx = withEffortPin(ctx, effort)
	}

	return ctx, out
}

// applied is apply, with the items the compaction covered (none when it
// did not apply).
func (c *compactor) applied(input []llm.Item) ([]llm.Item, []llm.Item) {
	c.mu.Lock()
	input = c.expandLocked(input)
	c.settleLocked(input)
	if c.record == nil {
		c.mu.Unlock()
		return input, nil
	}
	out, n, err := c.projectLocked(input)
	if err == nil {
		c.mu.Unlock()
		return out, input[1 : 1+n]
	}
	again := c.job != nil
	c.stale = true
	if c.blockStaleClearLocked() {
		c.mu.Unlock()
		return nil, nil
	}
	c.mu.Unlock()
	c.reportStale(err, again)

	return input, nil
}

// A summary can consume the last pending desktop result, but the original
// output is still below the clear floor. Never send that history to either
// the summary model or the next response. An explicit /clear can replace it.
func (c *compactor) blockStaleClearLocked() bool {
	if c.record == nil || c.record.Floor == 0 && len(c.record.ClearedResults) == 0 {
		return false
	}
	c.clearErr = errors.New("the saved /clear no longer matches the session; no request sent. Use /clear to start fresh")

	return true
}

// reportStale reports, once, that the record does not match the history
// (err), and that the full history goes out, or compacts again.
func (c *compactor) reportStale(err error, again bool) {
	c.mu.Lock()
	report, trigger := !c.reported, compaction.Trigger("")
	c.reported = true
	if c.record != nil {
		trigger = c.record.Trigger
	}
	c.mu.Unlock()
	if !report {
		return
	}
	msg := "the saved compaction no longer matches the session; sending the full history"
	if again {
		msg = "the saved compaction no longer matches the session; compacting the full history again"
	}
	if !errors.Is(err, compaction.ErrMismatch) {
		msg = err.Error()
	}
	c.emit(engine.Compacted{At: time.Now(), Trigger: trigger, Err: msg, Stale: true})
}

// overflow stops a request after a failed compaction when its history is
// estimated to be over the model's window, with why, instead of sending a
// request the provider can only refuse. Without a failure the request goes
// out: the estimate is not exact, and the provider has the last word.
func (c *compactor) overflow(input []llm.Item, tools []llm.Tool) error {
	c.mu.Lock()
	failed := c.failed
	var est compaction.Estimator
	if failed != nil {
		est, tools = c.estimateToolsLocked(tools, false)
	}
	est.Reasoned = maps.Clone(est.Reasoned) // the estimate runs without c.mu
	c.mu.Unlock()
	if failed == nil {
		return nil
	}
	window := compaction.ContextWindow(c.next.currentModel(), c.window, c.windows)
	if used := est.Request(llm.InputForTools(input, tools)); used > window {
		return fmt.Errorf("%w: it is about %d tokens, the window %d, and compacting it failed (%w); the request was not sent", errTooLarge, used, window, failed)
	}

	return nil
}

// lastUsage is the context the session's last model response used (input
// plus output tokens), so automatic compaction also works on a resumed run;
// the reasoning tokens behind each reasoning item of its responses; and the
// tool tokens the last response that reported them counted (tools false:
// none did).
func lastUsage(ctx context.Context, store sessionstore.Store, id session.ID, history *toolHistory) (used int64, reasoned compaction.Reasoned, toolTokens int64, tools bool, err error) {
	items, err := allItems(ctx, store, id)
	if err != nil {
		return 0, nil, 0, false, err
	}
	reasoned = compaction.Reasoned{}
	for _, item := range items {
		history.recordHistorical(id, item)
		if r, ok := item.Data.(sessionstore.ModelResponse); ok {
			reasoned.Add(r.Response.Output, r.Response.Usage)
			if n, ok := compaction.ReportedToolTokens(r.Response.Usage); ok {
				toolTokens, tools = n, true
			}
		}
	}

	return usageIn(items), reasoned, toolTokens, tools, nil
}

// usageIn is the context the last model response among the items used.
func usageIn(items []sessionstore.Item) int64 {
	var used int64
	for _, item := range items {
		if r, ok := item.Data.(sessionstore.ModelResponse); ok {
			used = r.Response.Usage.InputTokens + r.Response.Usage.OutputTokens
		}
	}

	return used
}
