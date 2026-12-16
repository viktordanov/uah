package compaction

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"log/slog"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
)

// Strategy decides what a compaction does: from the history, the latest
// record, and the trigger, it makes the next record, with its stats. The
// engine decides when to compact, saves the record, and reports it; Apply
// rewrites each later request with it. Automatic is the default.
type Strategy interface {
	Compact(ctx context.Context, req Request, env Env) (Record, error)
}

// Request is one compaction to make.
type Request struct {
	// Input is the model request's history, the system message first.
	Input []llm.Item
	// Receipts are terminal operations aligned to Input. Historical
	// enables the original output-text heuristic only for offline replay.
	Notices    []PatchNotice // verified apply_patch results aligned to Input
	Receipts   []Receipt
	Historical bool
	// Outstanding lists calls that could still produce a result when
	// Input was built. A progress update cannot close one of these calls.
	Outstanding []string
	// Latest is the session's latest compaction; nil when there is none or
	// it no longer matches the history.
	Latest  *Record
	Trigger Trigger
	// ClearID ties a durable clear to the pending session request.
	ClearID string
	// ResetContext is the durable boundary for a clear with preparation off.
	ResetContext string
	// Focus is what a /compact asked the summary to focus on.
	Focus string
	// Used is the context in use when the compaction was due (Stats.Before),
	// and Start when it started (Stats.Duration).
	Used  int64
	Start time.Time
}

// withUniqueElisions resolves saved IDs before any step splits the
// input. A newer call in the retained tail can restore a whole response
// in the summary prefix. Do not carry that ID onto the newer call.
func (r Request) withUniqueElisions() Request {
	if r.Latest != nil && (len(r.Latest.Elided) > 0 || len(r.Latest.Deleted) > 0) {
		resolved := r.Latest.uniqueElisions(r.Input)
		r.Latest = &resolved
	}

	return r
}

// Env is what a strategy can use: the model's window and the automatic
// limit, the settings, the summary call, and the provider's remote
// compaction when it has one.
type Env struct {
	Window int64
	// Limit is the automatic limit for the window; 0 means never.
	Limit    int64
	Settings Settings
	// Model is the session's current model; the summary model is
	// Settings.Model when set.
	Model string
	// Summarize writes a summary of the history as the model sees it.
	Summarize Summarizer
	// Remote is the provider's remote compaction; nil when the provider
	// has none or remote_compaction is off.
	Remote RemoteCompactor
	// Logger gets a line when a step falls back (nil: none).
	Logger *slog.Logger
	// Reasoned are the reasoning tokens behind the history's reasoning
	// items, for the estimates (Estimator); nil estimates them from their
	// length. Tools is the tokens of the request's tool definitions.
	Reasoned Reasoned
	Tools    int64
}

// Estimator is the estimate for the session's current model.
func (e Env) Estimator() Estimator {
	return Estimator{Model: e.Model, Reasoned: e.Reasoned, Tools: e.Tools}
}

// RemoteCompactor asks the provider for its encrypted compaction item over
// view, the covered history as the model sees it, system message first.
// It returns the item and what the call used.
type RemoteCompactor interface {
	CompactRemote(ctx context.Context, view []llm.Item) (jsontext.Value, llm.Usage, error)
}

// ErrNothingToCompact means the history has no item a compaction could
// cover yet.
var ErrNothingToCompact = errors.New("there is nothing to compact yet")

// summaryModel is the model that writes the summary: compact_model, or the
// session's current model, as Codex's local compaction uses.
func (e Env) summaryModel() string {
	if e.Settings.Model != "" {
		return e.Settings.Model
	}

	return e.Model
}

// measure is a compaction's stats before its summary's: the context in use
// before, the estimate of the request after (est), the phase, and the time
// since the start.
func measure(req Request, rec Record, method Method, est Estimator) Stats {
	stats := Stats{Strategy: method, Phase: PhaseOf(req.Input), Before: req.Used, Duration: time.Since(req.Start).Milliseconds()}
	if view, err := Apply(req.Input, rec); err == nil {
		stats.After = est.Request(view)
	}

	return stats
}

// carry brings forward what the latest compaction keeps: the floor a
// /clear set, and the elided and deleted calls still after the covered
// items.
func carry(rec *Record, req Request) {
	if req.Latest != nil {
		rec.Floor = min(req.Latest.Floor, rec.Covered)
		// A summary keeping all recent calls can stop exactly at the
		// clear. Its last result may still be a transient deadline.
		if rec.Covered == req.Latest.Covered && req.Latest.StableShape != "" {
			rec.StableCovered, rec.StableShape = req.Latest.StableCovered, req.Latest.StableShape
		}
		rec.ResetContext = req.Latest.ResetContext
		rec.ClearID = req.Latest.ClearID
		rec.ClearBaseline = req.Latest.ClearBaseline
		if len(req.Latest.ClearedResults)+len(req.Latest.OverlappingResults) > 0 {
			start := min(req.Latest.Covered, rec.Covered)
			req.Latest.afterClear(req.Input[1+start:1+rec.Covered], rec)
		}
		rec.Elided = StillElided(req.Input[1+rec.Covered:], req.Latest.Elided)
		rec.Deleted = StillElided(req.Input[1+rec.Covered:], req.Latest.Deleted)
	}
	for _, note := range req.Notices {
		if note.Call > rec.Floor && note.Result <= rec.Covered && len(note.rules(req.Input[1:])) != 0 {
			rec.Notices = append(rec.Notices, note)
		}
	}
}

// view is the first 1+covered items of the history as the model sees them:
// with the latest compaction applied, or as they are when there is none.
func (r Request) view(covered int) []llm.Item {
	items := r.Input[:1+covered]
	if r.Latest != nil {
		if out, err := r.Latest.apply(items); err == nil {
			items = out
		}
	}

	return ProjectGoalSkills(items)
}
