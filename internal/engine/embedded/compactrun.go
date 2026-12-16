package embedded

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
)

// run summarizes the history as the model would see it, records the
// compaction, and reports it. A summary failure can keep the old
// history. A failed clear must never forward it to the provider.
func (c *compactor) run(ctx context.Context, job *compactionJob, req llm.Request, opts llm.RequestOptions, ask compactionAsk) {
	defer close(job.done)
	defer job.cancel()
	trigger := ask.trigger
	started := engine.CompactionStarted{At: time.Now(), Trigger: trigger, Tokens: ask.used}
	if trigger == compaction.TriggerClear {
		// Stop in-flight reads before saving the cut. A failed clear
		// cannot resume the old context either.
		c.invalidateDesktop()
		ask.clearID = cmp.Or(ask.clearID, clearRequestID(c.clearBaseline(ask.clear)))
		started.ClearID = ask.clearID
	}
	c.emit(started)
	var rec compaction.Record
	input, err := c.historyForSummary(ctx, req.Input, &ask)
	if err == nil {
		req.Input = input
		var adopted bool
		if ask.candidate != nil {
			rec, adopted = c.adopt(ctx, req, ask.candidate, ask.used)
			c.mu.Lock()
			c.background = nil
			c.mu.Unlock()
		}
		if adopted {
			// Late work counts toward this request but not toward the
			// retained prefix used by the still-full guard.
			req.Input = input[:ask.candidate.items]
		} else if err = ctx.Err(); err == nil {
			rec, err = c.compact(ctx, req, opts, ask)
		}
	}
	// A failed summary, unlike a clear, can keep the old context.
	emptyClear := trigger == compaction.TriggerClear && errors.Is(err, compaction.ErrNothingToCompact)
	if err == nil || emptyClear {
		// A queued job could have consumed the initial reset while the
		// record was being written. Do not retain its observation.
		c.invalidateDesktop()
	}
	if emptyClear {
		c.mu.Lock()
		c.job, c.clearErr = nil, nil
		c.mu.Unlock()
		c.emit(engine.Compacted{At: time.Now(), Trigger: trigger, ClearID: started.ClearID})

		return
	}
	if err != nil {
		job.interrupted = ctx.Err() != nil
		c.compactionFailed(started, err, job.interrupted)

		return
	}
	c.savePrefix(ctx, ask.cursor)
	warning, prefix := c.stillFull(req.Input, req.Tools, rec, trigger)
	c.prepared.confirmNotices(rec)
	c.mu.Lock()
	c.job = nil
	if trigger == compaction.TriggerClear {
		c.clearErr = nil
	}
	c.record, c.stale, c.used = &rec, false, 0
	c.attempted, c.responded = false, false
	c.autoFailures, c.failed = 0, nil
	// A summary or a remote compaction that the estimate did not already
	// find still full is measured by the next response; an elision only
	// is not: a still-full one leads to a summary next time.
	c.autoPrefix = prefix
	c.measureAuto = prefix > 0 && warning == "" && (rec.Stats == nil || rec.Stats.Strategy != compaction.StrategyElide)
	if warning != "" {
		// Another compaction cannot shrink what stays: the system prompt,
		// the kept user messages, and a summary.
		c.autoFailures = maxAutoFailures
	}
	c.mu.Unlock()
	if c.logger != nil && rec.Stats != nil {
		c.logger.LogAttrs(ctx, slog.LevelInfo, "compacted the context",
			append([]slog.Attr{slog.String("trigger", string(trigger))}, rec.Stats.Attrs()...)...)
	}
	c.emit(engine.Compacted{At: time.Now(), Trigger: trigger, ClearID: started.ClearID, Summary: rec.Summary, Warning: warning, Stats: rec.Stats})
}

func (c *compactor) compactionFailed(started engine.CompactionStarted, err error, interrupted bool) {
	trigger := started.Trigger
	c.mu.Lock()
	c.job = nil
	if trigger == compaction.TriggerClear {
		c.clearErr = fmt.Errorf("could not save /clear, no request sent: %w", err)
	}
	if trigger == compaction.TriggerAuto && !interrupted {
		c.autoFailures++
	}
	if !interrupted {
		c.failed = err
	}
	c.mu.Unlock()
	if interrupted {
		err = fmt.Errorf("interrupted: %w", err)
	}
	c.emit(engine.Compacted{At: time.Now(), Trigger: trigger, ClearID: started.ClearID, Err: err.Error(), Interrupted: interrupted})
}

// stillFull warns when an automatic compaction left the context at or
// near the automatic limit: without the warning, and the stop that goes
// with it, every later request would compact again. Its second result
// is the length of the retained prefix in the rewritten request.
func (c *compactor) stillFull(input []llm.Item, tools []llm.Tool, rec compaction.Record, trigger compaction.Trigger) (string, int) {
	limit := c.autoLimit()
	if trigger != compaction.TriggerAuto || limit == 0 {
		return "", 0
	}
	// Project the job's non-pending history, including any calls kept
	// verbatim. Pending items contain no calls and cannot change the
	// projection of this prefix. A promoted refusal can remove a pending
	// correction, so counting backwards from the end would lose a summary.
	end := len(input) - pendingCount(input, rec.Covered)
	view, err := compaction.Apply(input[:end], rec)
	if err != nil {
		return "", 0
	}
	c.mu.Lock()
	est := c.estimatorLocked(tools)
	est.Reasoned = maps.Clone(est.Reasoned)
	c.mu.Unlock()
	view = compaction.ProjectGoalSkills(view)
	kept := est.Request(view)
	if kept*100 < limit*stillFullPercent {
		return "", len(view)
	}

	return fmt.Sprintf("the context is still about %d tokens after compacting, near the automatic limit of %d; "+
		"automatic compaction stops for this run (/compact still works)", kept, limit), len(view)
}

// Only the foreground job reports mismatches and runs PreCompact.
func (c *compactor) beforeCompaction(ctx context.Context, ask compactionAsk) error {
	if ask.prepare || ask.trigger == compaction.TriggerClear {
		return nil
	}
	c.mu.Lock()
	stale := c.stale
	c.mu.Unlock()
	if stale {
		c.reportStale(compaction.ErrMismatch, true)
	}
	if c.before != nil {
		return c.before(ctx, ask.trigger)
	}

	return nil
}

// request includes the same evidence and outstanding calls when checking
// live elision as when actually compacting.
func (ask compactionAsk) request(input []llm.Item, latest *compaction.Record, start time.Time) compaction.Request {
	return compaction.Request{
		Input: input, Latest: latest, Trigger: ask.trigger, Focus: ask.focus, Used: ask.used, Start: start,
		Receipts:    ask.history.receipts(input, ask.boundary),
		Notices:     ask.history.patchResults(input, ask.boundary),
		Outstanding: ask.boundary.outstanding(),
	}
}

// compact prepares a record. Only a foreground job can append to the log.
func (c *compactor) compact(ctx context.Context, req llm.Request, opts llm.RequestOptions, ask compactionAsk) (compaction.Record, error) {
	start := time.Now()
	if err := c.beforeCompaction(ctx, ask); err != nil {
		return compaction.Record{}, fmt.Errorf("compaction was stopped: %w", err)
	}
	latest := c.latest(req.Input, ask.history)
	strategy := c.strategy
	if strategy == nil {
		strategy = compaction.Automatic{Preparing: ask.prepare}
	}
	creq := ask.request(req.Input, latest, start)
	if ask.trigger == compaction.TriggerClear {
		creq.ClearID = ask.clearID
		c.clearRequest(&creq, ask.clear)
	}
	env := c.env(req, opts, ask, latest)
	rec, err := strategy.Compact(ctx, creq, env)
	if ask.prepare {
		return rec, err
	}
	if err != nil {
		return compaction.Record{}, err
	}
	if ask.trigger == compaction.TriggerClear {
		rec.ClearedResults = ask.history.clearedDesktopCalls(creq.Input[1:1+rec.Covered], ask.clear.recovered())
		// A newer live request can reuse a recovered cut. Acknowledge
		// both the new request and the marker that supplied the cut.
		if id := c.clearBaseline(ask.clear); ask.clear.recovered() || clearRequestID(id) == ask.clearID {
			rec.ClearBaseline = id
		}
	}
	err = c.log.Append(rec)
	if err != nil && env.Remote != nil && rec.Stats != nil && rec.Stats.Strategy == compaction.StrategyRemote && ctx.Err() == nil {
		// A remote record that cannot be saved is a failed remote
		// compaction: the strategy runs again without it, as Codex falls
		// back to the local summary.
		if c.logger != nil {
			c.logger.LogAttrs(ctx, slog.LevelWarn, "remote compaction failed; summarizing locally", slog.String("error", err.Error()))
		}
		env.Remote = nil
		if rec, err = strategy.Compact(ctx, creq, env); err != nil {
			return compaction.Record{}, err
		}
		err = c.log.Append(rec)
	}
	if err != nil {
		return compaction.Record{}, err
	}

	return rec, nil
}

// A completed read may already be queued when the clear starts. Its
// result can follow the cut, even on replay. Count it at the cut, not
// at the later turn boundary where it may already have completed.
func (h *toolHistory) clearedDesktopCalls(covered []llm.Item, recovered bool) []string {
	var superseded map[marker]bool
	scripts := map[marker]bool{}
	if h != nil {
		h.mu.Lock()
		superseded = maps.Clone(h.superseded)
		for id := range h.scripted {
			scripts[h.shells[id]] = true
		}
		h.mu.Unlock()
	}
	type group struct {
		open    int
		desktop bool
	}
	pending := map[string]group{}
	seen := map[string]int{}
	for _, item := range covered {
		switch v := item.Data.(type) {
		case llm.ToolCall:
			seen[v.CallID]++
			at := marker{id: v.CallID, n: seen[v.CallID]}
			if superseded[at] {
				continue
			}
			g := pending[v.CallID]
			g.open++
			// A crash can lose the in-memory mark even for a command
			// already terminal at startup but still open at the saved cut.
			g.desktop = g.desktop || v.Name == mcp.ComputerTool || scripts[at] || recovered && v.Name == tool.BashName
			pending[v.CallID] = g
		case llm.ToolResult:
			if compaction.ClearProgress(item) {
				continue
			}
			g := pending[v.CallID]
			g.open--
			if g.open > 0 {
				pending[v.CallID] = g
			} else {
				delete(pending, v.CallID)
			}
		}
	}
	// When calls share an ID, any unfinished one could be the desktop
	// action. Save one entry per result still due at the cut.
	var ids []string
	for id, g := range pending {
		if g.desktop {
			for range g.open {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)

	return ids
}

func (c *compactor) clearBaseline(g *liveClear) string {
	if g != nil && len(g.notes) > 0 {
		return g.notes[0].ID
	}

	return c.clearID
}

// latest is a copy of the session's latest compaction, nil when there is
// none or it no longer matches the history.
func (c *compactor) latest(input []llm.Item, h *toolHistory) *compaction.Record {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.latestLocked(input, h)
}

func (c *compactor) latestLocked(input []llm.Item, h *toolHistory) *compaction.Record {
	if c.record == nil || c.stale {
		return nil
	}
	rec := *c.record
	h.alignDesktopTail(&rec, input)

	return &rec
}

// env is what the strategy may use for this compaction: the current
// model's window and automatic limit, the settings, the local summary
// call, and the provider's remote compaction when it is on.
func (c *compactor) env(req llm.Request, opts llm.RequestOptions, ask compactionAsk, latest *compaction.Record) compaction.Env {
	env := compaction.Env{
		Window:    compaction.ContextWindow(c.next.currentModel(), c.window, c.windows),
		Limit:     c.autoLimit(),
		Settings:  c.settings,
		Model:     c.next.currentModel(),
		Summarize: c.localSummary(req.Model.ReasoningEffort, opts.CacheKey, ask.focus, req.Tools),
		Logger:    c.logger,
	}
	c.mu.Lock()
	est := c.estimatorLocked(req.Tools)
	env.Reasoned, env.Tools = maps.Clone(est.Reasoned), est.Tools // a snapshot: the strategy runs without c.mu
	c.mu.Unlock()
	if c.remote {
		env.Remote = remoteCompactor{c: c, req: req, opts: opts, latest: latest}
	}

	return env
}

// localSummary asks the summary model with the configured prompt and the
// user's focus. The effort is compact_effort, else the session's; the
// window is the summary model's.
func (c *compactor) localSummary(effort llm.ReasoningEffort, cacheKey, focus string, tools []llm.Tool) compaction.Summarizer {
	if c.settings.Effort != "" {
		effort = c.settings.Effort
	}
	window := compaction.ContextWindow(c.next.currentModel(), c.window, c.windows)
	if c.settings.Model != "" && c.settings.Model != c.next.currentModel() {
		window = compaction.ContextWindow(c.settings.Model, 0, c.windows)
	}

	c.mu.Lock()
	est := c.estimatorLocked(tools)
	est.Reasoned = maps.Clone(est.Reasoned) // a snapshot, taken under c.mu
	c.mu.Unlock()
	est.Model = cmp.Or(c.settings.Model, est.Model)

	return func(ctx context.Context, view []llm.Item) (compaction.Summary, error) {
		return compaction.Summarize(ctx, compaction.SummaryCall{ // Summarize wraps its errors
			Preparing: preparingSummary(ctx),
			Adapter:   c.next.direct(), Model: c.settings.Model, Effort: effort, CacheKey: cacheKey,
			Window: window, Prompt: c.settings.SummaryPrompt(focus), Estimate: est,
		}, view)
	}
}

// pendingTokens counts only what survived in the projected tail, including
// any later messages and results that joined the running job.
func pendingTokens(view []llm.Item, prefix int) int64 {
	return compaction.EstimateTokens(view[min(prefix, len(view)):])
}

// pendingCount identifies the pending suffix of the raw job input.
// It can have a different length after applying the record.
func pendingCount(input []llm.Item, covered int) int {
	return max(len(input)-1-max(compaction.Coverable(input), covered), 0)
}
