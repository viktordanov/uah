package compaction

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
)

// Automatic is uah's default strategy. A /clear drops everything with no
// model call. Otherwise it tries, in this order, and stops at the first
// that works:
//
//  1. Elision, for an automatic compaction only: the old tool outputs the
//     elision rules pick become stubs, on top of the latest compaction.
//  2. The provider's remote compaction, when Env.Remote is set and the
//     /compact has no focus, which only a summary prompt can take.
//  3. A local summary of all but the last tool calls, with the state
//     ledger.
type Automatic struct {
	// Preparing limits a speculative attempt to one strategy. A failed
	// remote call can still fall back locally when compaction is due.
	Preparing bool
}

// Compact makes the next record; see Automatic.
func (a Automatic) Compact(ctx context.Context, req Request, env Env) (Record, error) {
	if req.Trigger == TriggerClear {
		return clearAll(req)
	}
	req = req.withUniqueElisions()
	if req.Trigger == TriggerAuto {
		if rec, ok := elide(req, env); ok {
			return rec, nil
		}
	}
	if env.Remote != nil && strings.TrimSpace(req.Focus) == "" {
		rec, err := remote(ctx, req, env)
		switch {
		case err == nil:
			return rec, nil
		case a.Preparing || ctx.Err() != nil || errors.Is(err, ErrNothingToCompact):
			return Record{}, err
		}
		// The local summary runs instead, as Codex falls back.
		if env.Logger != nil {
			env.Logger.LogAttrs(ctx, slog.LevelWarn, "remote compaction failed; summarizing locally", slog.String("error", err.Error()))
		}
	}

	return summarize(ctx, req, env)
}

// clearAll records a /clear: every item so far is dropped from what the
// model sees, with no summary and no model call. The session file keeps
// them.
func clearAll(req Request) (Record, error) {
	covered := coverable(req.Input, req.ResetContext == "")
	// A projected child may inherit only user messages and settings.
	// A matched summary or earlier clear separates them from pending input.
	if old := req.Latest; old != nil && old.validRange() &&
		old.Covered > covered && old.Covered < len(req.Input) &&
		old.matches(req.Input[1:1+old.Covered]) == nil {
		covered = old.Covered
	}
	// A named clear before the first task still needs a durable receipt.
	// Otherwise a lost sidecar acknowledgement could drop later tasks.
	if len(req.Input) == 0 || req.ClearID == "" && covered == 0 {
		return Record{}, ErrNothingToCompact
	}
	rec, err := NewRecordCovering(req.Input, covered, "", TriggerClear, "", time.Now().UTC())
	rec.Floor, rec.ResetContext = covered, req.ResetContext
	if err != nil {
		return Record{}, err
	}
	if err := rec.saveClearShape(req.Input); err != nil {
		return Record{}, err
	}
	rec.ClearID = req.ClearID
	stats := measure(req, rec, StrategyClear, Estimator{})
	rec.Stats = &stats

	return rec, nil
}

// elideEnough is how far under the automatic limit an elision pass must
// bring the context to replace a summary, in quarters: otherwise the next
// few requests would compact again.
const elideEnough = 3

// CanElide checks the live history before waiting for a prepared summary.
// The ordinary compaction recomputes the record at the final boundary.
func (r Request) CanElide(env Env) bool {
	_, ok := elide(r.withUniqueElisions(), env)

	return ok
}

// elide tries the cheaper step first: the old tool outputs the elision
// rules pick become stubs, or whole responses are deleted in ShapeDelete,
// on top of the latest compaction. ok is false
// when elision is off, picks nothing, or would leave the context above
// three quarters of the automatic limit; the summary runs then.
func elide(req Request, env Env) (Record, bool) {
	var base Record
	if req.Latest != nil {
		base = *req.Latest
	}
	view, err := base.apply(req.Input)
	if err != nil {
		return Record{}, false // the summary handles a mismatch
	}
	shape := env.Settings.Elision.ShapeFor(env.Model)
	// A stored ID also hides every later result from that call. Keep
	// outstanding calls and evidence still awaiting a summary.
	ids := env.Settings.Elision.ToHide(view, req.keepResults(base.Hidden()), shape)
	if len(ids) == 0 {
		return Record{}, false
	}
	rec := base.WithHidden(ids, shape)
	rec.Trigger, rec.At, rec.Stats = TriggerAuto, time.Now().UTC(), nil
	stats := measure(req, rec, StrategyElide, env.Estimator())
	if stats.After > env.Limit*elideEnough/4 {
		return Record{}, false
	}
	stats.Elided = len(rec.Elided) + len(rec.Deleted)
	rec.Stats = &stats

	return rec, true
}

// summarize covers all but the last tool calls with a summary of the
// history as the model sees it, and adds the state ledger.
func summarize(ctx context.Context, req Request, env Env) (Record, error) {
	covered := coverage(req, env)
	if covered == 0 {
		return Record{}, ErrNothingToCompact
	}
	if env.Summarize == nil {
		return Record{}, errors.New("the compaction has no summary call")
	}
	summary, err := env.Summarize(ctx, req.view(covered))
	if err != nil {
		return Record{}, err
	}
	rec, err := NewRecordCovering(req.Input, covered, summary.Text, req.Trigger, env.summaryModel(), time.Now().UTC())
	if err != nil {
		return Record{}, err
	}
	rec.Keep, rec.Focus = env.Settings.KeepFor(env.Window), strings.TrimSpace(req.Focus)
	if err := carry(&rec, req); err != nil {
		return Record{}, err
	}
	rec.Ledger = req.ledger(rec, env.Settings.ledgerTokens())
	stats := measure(req, rec, StrategyLocal, env.Estimator())
	stats.SummaryTokens, stats.Call = int64(ApproxTokens(summary.Text)), UsageOf(summary.Usage)
	stats.LedgerTokens, stats.Elided = int64(ApproxTokens(rec.Ledger)), len(rec.Elided)+len(rec.Deleted)
	rec.Stats = &stats

	return rec, nil
}

// coverage is how many items a summary covers: all but the new messages
// and the last compact_keep_recent_calls tool calls, which stay verbatim;
// never less than the latest compaction covers, and everything when the
// kept calls would take more than a quarter of the window.
func coverage(req Request, env Env) int {
	floor := latestFloor(req)
	all := max(Coverable(req.Input), floor)
	covered := max(CoverableKeeping(req.Input, env.Settings.KeepCalls), floor)
	if covered == 0 || env.Estimator().Tokens(req.Input[1+covered:]) > env.Window/4 {
		return all
	}

	return min(covered, all)
}

// remoteFit is the share of the window, in percent, a remote compaction's
// history is trimmed to: Codex's 95.
const remoteFit = 95

// errRemoteTooLarge sends a history still over the window with every tool
// output a stub to the local summary, which drops its oldest items to fit,
// as Codex's local compaction does; the provider would refuse it whole.
var errRemoteTooLarge = errors.New("the history is larger than the model's window")

// remote asks the provider for Codex's remote compaction of the history as
// the model sees it (Env.Remote). The record keeps the user messages up to
// Codex's 64,000 tokens, then the item, then uah's ledger. The covered
// range is Codex's: everything but the new messages. A history over
// remoteFit of the window has its newest tool outputs stubbed for the call
// only, as Codex's remote compaction trims it; the record, the ledger, and
// the stats are of the history as it is.
func remote(ctx context.Context, req Request, env Env) (Record, error) {
	covered := max(Coverable(req.Input), latestFloor(req))
	if covered == 0 {
		return Record{}, ErrNothingToCompact
	}
	est := env.Estimator()
	view, stubbed, _ := est.ElideToFit(req.view(covered), env.Window*remoteFit/100-est.Tools)
	if est.Request(view) > env.Window {
		return Record{}, errRemoteTooLarge
	}
	if len(stubbed) > 0 && env.Logger != nil {
		env.Logger.LogAttrs(ctx, slog.LevelInfo, "stubbed the newest tool outputs to fit the remote compaction",
			slog.Int("outputs", len(stubbed)),
			slog.Int64("tokens", est.Request(view)),
			slog.Int64("window", env.Window))
	}
	item, usage, err := env.Remote.CompactRemote(ctx, view)
	if err != nil {
		return Record{}, err // the coordinator's model errors read as they are
	}
	rec, err := NewRecordCovering(req.Input, covered, "", req.Trigger, env.Model, time.Now().UTC())
	if err != nil {
		return Record{}, err
	}
	rec.Remote, rec.Keep = item, env.Settings.RemoteKeepFor(env.Window)
	if err := carry(&rec, req); err != nil {
		return Record{}, err
	}
	rec.Ledger = req.ledger(rec, env.Settings.ledgerTokens())
	stats := measure(req, rec, StrategyRemote, env.Estimator())
	// The placeholder stands for the item, about as large as the call's output.
	stats.After += RemoteItemExtra(rec, usage.OutputTokens)
	stats.SummaryTokens, stats.Call = usage.OutputTokens, UsageOf(usage)
	stats.LedgerTokens, stats.Elided = int64(ApproxTokens(rec.Ledger)), len(rec.Elided)+len(rec.Deleted)
	rec.Stats = &stats

	return rec, nil
}

// latestFloor is how many items of the input the latest compaction covers,
// when there is one that fits: a new compaction covers at least as many, so
// a /clear stays cleared even when the messages after it are pending again.
func latestFloor(req Request) int {
	if req.Latest == nil || req.Latest.Covered > len(req.Input)-1 {
		return 0
	}

	return req.Latest.Covered
}
