package embedded

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/llmcall"
)

// One optional preparation per automatic interval. It belongs to this run,
// never to the session. Only a regular compaction job may publish a result.
type backgroundSummary struct {
	done    chan struct{}
	cancel  context.CancelFunc
	discard bool // protected by compactor.mu
	base    *compaction.Record
	model   string
	variant variant
	effort  llm.ReasoningEffort
	tools   string
	items   int

	// Published by closing done. Do not retain the request or a context.
	hash   string
	record *compaction.Record
}

type backgroundKey struct{}

func preparingSummary(ctx context.Context) bool {
	return ctx.Value(backgroundKey{}) != nil
}

// Start only when work is continuing after a model reply. Never expand a
// restored checkpoint or run a hook on speculation. At the default settings
// the interval is 75–90% of the window, including any lower token cap.
func (c *compactor) prepareLocked(req llm.Request, opts llm.RequestOptions, b toolBoundary, used int64) {
	if !c.settings.Background || !c.responded || c.attempted || c.stale || used == 0 ||
		c.anchor != nil || c.strategy != nil || len(b.open) != 0 || len(req.Input) > 65536 {
		return
	}
	limit := c.autoLimit()
	if limit == 0 || used < limit-limit/6 || used >= limit {
		return
	}
	key := toolsKey(req.Tools)
	if key == "?" {
		return
	}
	// A stream that keeps trickling in need not be idle. Give speculative
	// work the normal bound for an auxiliary call, even on a long run.
	ctx, cancel := context.WithTimeout(context.WithValue(c.ctx, backgroundKey{}, true), llmcall.DefaultTimeout)
	bg := &backgroundSummary{
		done: make(chan struct{}), cancel: cancel, base: c.record,
		model: c.next.currentModel(), variant: c.next.current(),
		effort: req.Effort(), tools: key, items: len(req.Input),
	}
	c.background, c.attempted = bg, true
	// Core items and schemas are immutable. Own the slice headers and
	// backing arrays so appending or filtering the live input cannot alias.
	req.Input, req.Tools = slices.Clone(req.Input), slices.Clone(req.Tools)
	ask := compactionAsk{trigger: compaction.TriggerAuto, used: used, history: c.history, boundary: b, prepare: true}
	go c.prepareSummary(ctx, bg, req, opts, ask)
}

func (c *compactor) prepareSummary(ctx context.Context, bg *backgroundSummary, req llm.Request, opts llm.RequestOptions, ask compactionAsk) {
	defer close(bg.done)
	defer bg.cancel()
	hash, err := compaction.Hash(req.Input)
	if err != nil || ctx.Err() != nil {
		return
	}
	rec, err := c.compact(ctx, req, opts, ask)
	// Recompute cheap elisions at the actual boundary. Avoid retaining a
	// large provider response or a summary that covers no new history.
	if err != nil || ctx.Err() != nil || rec.Stats == nil || rec.Stats.Strategy == compaction.StrategyElide ||
		len(rec.Remote)+len(rec.Summary)+len(rec.Ledger) > 4<<20 ||
		bg.base != nil && rec.Covered <= bg.base.Covered {
		return
	}
	bg.hash, bg.record = hash, &rec
	if c.logger != nil {
		c.logger.LogAttrs(ctx, slog.LevelDebug, "prepared background compaction", rec.Stats.Attrs()...)
	}
}

func (c *compactor) cancelBackgroundLocked() {
	if bg := c.background; bg != nil {
		bg.discard = true
		bg.cancel()
	}
}

func (c *compactor) cancelBackground() {
	if c != nil {
		c.mu.Lock()
		c.cancelBackgroundLocked()
		c.mu.Unlock()
	}
}

// Later calls can make old outputs cheap to hide. If that is enough, a
// prepared summary must not win solely because it started earlier.
func (c *compactor) canElideLocked(req llm.Request, b toolBoundary) bool {
	if c.settings.Elision.AfterCalls <= 0 {
		return false
	}
	ask := compactionAsk{trigger: compaction.TriggerAuto, history: c.history, boundary: b}
	live := ask.request(req.Input, c.latestLocked(req.Input, c.history), time.Now())
	est := c.estimatorLocked(req.Tools)

	return live.CanElide(compaction.Env{
		Settings: c.settings, Limit: c.autoLimit(), Model: est.Model, Reasoned: est.Reasoned, Tools: est.Tools,
	})
}

// A steer can cancel the waiter but never owns the preparation. Wait only
// when a real compaction is due, and always outside the lock. A manual
// request or clear cancels preparation before starting its own work.
func (c *compactor) takeBackgroundLocked(trigger compaction.Trigger, req llm.Request, b toolBoundary) (*backgroundSummary, *compactionJob) {
	bg := c.background
	if bg == nil {
		return nil, nil
	}
	if bg.discard || trigger != compaction.TriggerAuto || c.stale || c.record != bg.base || len(req.Input) < bg.items ||
		c.next.currentModel() != bg.model || c.next.current() != bg.variant ||
		req.Effort() != bg.effort || toolsKey(req.Tools) != bg.tools || c.canElideLocked(req, b) {
		c.cancelBackgroundLocked()
	}
	select {
	case <-bg.done:
		if bg.discard || bg.record == nil {
			c.background = nil
			return nil, nil
		}

		// Keep it cancelable through the last check before the append.
		return bg, nil
	default:
		return nil, &compactionJob{done: bg.done, recheck: true}
	}
}

// The entire snapshot, including the system message and exact tool output,
// must still be a prefix. Shape alone is deliberately more permissive for
// replay. Reproject against the live tail and reject any stale or oversized
// result. The ordinary job owns the checkpoint, desktop reset and event.
func (c *compactor) adopt(ctx context.Context, req llm.Request, bg *backgroundSummary, used int64) (compaction.Record, bool) {
	if len(req.Input) < bg.items || ctx.Err() != nil {
		return compaction.Record{}, false
	}
	if hash, err := compaction.Hash(req.Input[:bg.items]); err != nil || hash != bg.hash {
		return compaction.Record{}, false
	}
	rec := *bg.record
	view, current, err := compaction.ApplyCurrent(req.Input, &rec)
	if err != nil || current != &rec {
		return compaction.Record{}, false
	}
	c.mu.Lock()
	est := c.estimatorLocked(req.Tools)
	est.Reasoned = maps.Clone(est.Reasoned)
	c.mu.Unlock()
	after := est.Request(compaction.ProjectGoalSkills(view))
	if rec.Stats.Strategy == compaction.StrategyRemote {
		after += compaction.RemoteItemExtra(rec, rec.Stats.SummaryTokens)
	}
	if after >= c.autoLimit() {
		return compaction.Record{}, false
	}
	rec.At = time.Now().UTC()
	stats := *rec.Stats
	stats.Before, stats.After = used, after
	rec.Stats = &stats
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil || bg.discard || c.pending != "" || c.stopped || c.stale ||
		c.record != bg.base || c.next.currentModel() != bg.model || c.next.current() != bg.variant {
		return compaction.Record{}, false
	}

	return rec, c.log.Append(rec) == nil
}
