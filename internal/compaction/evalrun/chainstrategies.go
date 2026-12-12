package evalrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// Compactor is one way of compacting, as the chained replay runs it: from
// the history so far (the system message first, the raw items after it)
// and the latest record (nil: none yet), the next record, and the input of
// the summary call it made (0: none). It is small on purpose, so a shared
// compaction strategy can take its place.
type Compactor interface {
	Compact(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error)
}

// CompactorFunc is a function that is a Compactor.
type CompactorFunc func(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error)

// Compact calls f.
func (f CompactorFunc) Compact(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
	return f(ctx, history, prev, env)
}

// Env is what a Compactor works with: the window, the automatic limit,
// where its summaries come from, and the session's estimator, as the
// engine's (estimates.at).
type Env struct {
	Window, Limit int64
	Summaries     *Summaries
	Estimate      compaction.Estimator
	// Remote is the provider's remote compaction (nil: none).
	Remote RemoteFor
}

// RemoteFor is the provider's remote compaction of one compaction: of
// history, the system message first, whose latest record is latest (nil:
// none), so the call can send that record's item and effort.
type RemoteFor func(history []llm.Item, latest *compaction.Record) compaction.RemoteCompactor

// Chained is a named Compactor.
type Chained struct {
	Name string
	// Opaque is a strategy whose summary the rules cannot read.
	Opaque    bool
	Compactor Compactor
	// Prompt, when set, is the prompt of its summaries instead of the
	// replay's (ChainOptions.Prompted gives them).
	Prompt string
}

// errNothingToCover means a compactor found nothing it can compact.
var errNothingToCover = errors.New("nothing to compact")

// ChainStrategies are the strategies the chained replay compares: Codex's
// local summary, the summary with uah's ledger, uah's automatic compaction
// (elision first, then a summary that keeps the last calls) with each
// elision shape (stubs in place, or the calls deleted whole) and, with
// stubs, its ledger capped at 2k, 4k and 8k tokens (S1c's candidates),
// Codex's remote
// shape, masking (hypothesis H1): every tool output older than the last
// n calls is a stub, and every call and reasoning item stays; and the
// probes' S4 (UahHybrid) and S5 (ClaudeCodeStyle).
func ChainStrategies() []Chained {
	return []Chained{
		{Name: "codex (summary)", Compactor: chainSummary(false)},
		{Name: "summary + ledger", Compactor: chainSummary(true)},
		{Name: "uah automatic (stub)", Compactor: chainAutomatic(compaction.DefaultElision, compaction.LedgerMaxTokens)},
		{Name: "uah automatic (delete)", Compactor: chainAutomatic(deleting(compaction.DefaultElision), compaction.LedgerMaxTokens)},
		{Name: "uah automatic (ledger 2k)", Compactor: chainAutomatic(compaction.DefaultElision, 2_000)},
		{Name: "uah automatic (ledger 4k)", Compactor: chainAutomatic(compaction.DefaultElision, 4_000)},
		{Name: "uah automatic (ledger 8k)", Compactor: chainAutomatic(compaction.DefaultElision, 8_000)},
		{Name: "codex remote (item ≈ summary)", Opaque: true, Compactor: CompactorFunc(chainRemote)},
		{Name: "mask (last 3 calls)", Compactor: chainMask(3)},
		{Name: "mask (last 5 calls)", Compactor: chainMask(5)},
		{Name: "mask (last 10 calls)", Compactor: chainMask(10)},
		hybridChained(),
		claudeCodeChained(),
	}
}

// OnlyChained are the strategies whose names are in names (all when
// empty).
func OnlyChained(all []Chained, names []string) []Chained {
	if len(names) == 0 {
		return all
	}
	var out []Chained
	for _, s := range all {
		for _, n := range names {
			if s.Name == n {
				out = append(out, s)
			}
		}
	}

	return out
}

// chainSummary covers every coverable item with a summary, as Codex's
// local compaction does, and adds uah's ledger when asked.
func chainSummary(ledger bool) CompactorFunc {
	tokens := 0
	if ledger {
		tokens = compaction.LedgerMaxTokens
	}

	return func(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
		return summaryCovering(ctx, history, compaction.Coverable(history), prev, env, tokens)
	}
}

// chainRemote is Codex's remote shape: the user messages up to 64,000
// tokens (a quarter of the window at most), then the provider's item, of
// the summary's size offline. The provider reads the whole view.
func chainRemote(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
	rec, call, err := summaryCovering(ctx, history, compaction.Coverable(history), prev, env, 0)
	if err != nil {
		return rec, call, err
	}
	rec.Keep = compaction.Settings{}.RemoteKeepFor(env.Window)
	rec.Summary = opaque(compaction.ApproxTokens(rec.Summary))

	return rec, call, nil
}

// RemoteChained is Codex's remote compaction made for real, as uah's
// Automatic makes it on a provider that has one: the view goes to the
// provider (Env.Remote) and its item replaces the covered history, after
// the user messages up to 64,000 tokens and before uah's ledger. There is
// no elision and no local summary to fall back on: a failed call fails the
// replay.
func RemoteChained() Chained {
	return Chained{Name: RemoteStrategy, Opaque: true, Compactor: CompactorFunc(chainRemoteLive)}
}

// RemoteStrategy is RemoteChained's name.
const RemoteStrategy = "codex remote (real)"

func chainRemoteLive(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
	if env.Remote == nil {
		return compaction.Record{}, 0, errors.New("the real remote compaction needs the provider's remote compaction")
	}
	req := compaction.Request{Historical: true, Input: history, Latest: prev, Trigger: compaction.TriggerAuto, Start: time.Now()}
	var failed bytes.Buffer // Automatic logs why the remote call failed before it falls back
	rec, err := compaction.Automatic{}.Compact(ctx, req, compaction.Env{
		Window: env.Window, Limit: env.Limit, Remote: env.Remote(history, prev),
		Summarize: func(context.Context, []llm.Item) (compaction.Summary, error) {
			return compaction.Summary{}, fmt.Errorf("the remote compaction failed: %s", strings.TrimSpace(failed.String()))
		},
		Logger: slog.New(slog.NewTextHandler(&failed, nil)),
	})
	if errors.Is(err, compaction.ErrNothingToCompact) {
		return compaction.Record{}, 0, errNothingToCover
	}
	if err != nil {
		return compaction.Record{}, 0, err
	}
	var call int64
	if rec.Stats != nil {
		call = rec.Stats.Call.Input
	}

	return rec, max(call, 1), nil
}

// elideEnough is how far under the limit uah's elision must bring the
// context to stand in for a summary, in quarters (the engine's
// elideEnough).
const elideEnough = 3

// chainAutomatic is the engine's automatic compaction (compactrun.go):
// the elision rules' stubs on top of the latest record when they bring
// the context to three quarters of the limit, else a summary with the
// ledger (capped at ledger tokens) that keeps the last calls
// (DefaultKeepCalls), carrying the stubs still in the tail.
func chainAutomatic(rules compaction.Elision, ledger int) CompactorFunc {
	return func(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
		if rec, ok, err := elideOn(history, prev, rules, env.Limit*elideEnough/4, env.Estimate); ok || err != nil {
			return rec, 0, err
		}

		return summaryCovering(ctx, history, coverage(history, compaction.DefaultKeepCalls, covered(prev), env), prev, env, ledger)
	}
}

// chainMask is hypothesis H1: every tool output older than the last n
// calls becomes a stub (short ones stay whole), every call and reasoning
// item stays. When that does not bring the context under the limit, it
// falls back to uah's summary.
func chainMask(n int) CompactorFunc {
	rules := compaction.Elision{AfterCalls: n}

	return func(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
		if rec, ok, err := elideOn(history, prev, rules, env.Limit-1, env.Estimate); ok || err != nil {
			return rec, 0, err
		}

		return summaryCovering(ctx, history, coverage(history, compaction.DefaultKeepCalls, covered(prev), env), prev, env, compaction.LedgerMaxTokens)
	}
}

// elideOn adds the outputs the rules pick to the latest record, in the
// rules' shape; ok is false when they pick none or leave the context over
// budget tokens.
func elideOn(history []llm.Item, prev *compaction.Record, rules compaction.Elision, budget int64, est compaction.Estimator) (compaction.Record, bool, error) {
	var base compaction.Record
	if prev != nil {
		base = *prev
	}
	view, err := compaction.Apply(history, base)
	if err != nil {
		return compaction.Record{}, false, fmt.Errorf("failed to apply the latest record: %w", err)
	}
	ids := rules.ToHide(view, base.Hidden(), rules.ShapeFor(""))
	if len(ids) == 0 {
		return compaction.Record{}, false, nil
	}
	rec := base.WithHidden(ids, rules.ShapeFor(""))
	after, err := compaction.Apply(history, rec)
	if err != nil || est.Request(after) > budget {
		return compaction.Record{}, false, err
	}

	return rec, true, nil
}

// covered is how many items the record covers (0: none).
func covered(rec *compaction.Record) int {
	if rec == nil {
		return 0
	}

	return rec.Covered
}

// coverage is the engine's: all but the new messages and the last keep
// calls, never less than the latest record covers, and everything when
// the kept calls would take more than a quarter of the window.
func coverage(history []llm.Item, keep, prev int, env Env) int {
	all := compaction.Coverable(history)
	n := max(compaction.CoverableKeeping(history, keep), prev)
	if n == 0 || env.Estimate.Tokens(history[1+n:]) > env.Window/4 {
		return all
	}

	return min(n, all)
}

// summaryCovering summarizes the first n items after the system message
// and makes the record: the cap on kept user messages for the window, the
// stubs of the latest record still in the tail, and the ledger capped at
// ledger tokens (0: none).
func summaryCovering(ctx context.Context, history []llm.Item, n int, prev *compaction.Record, env Env, ledger int) (compaction.Record, int64, error) {
	if n == 0 {
		return compaction.Record{}, 0, errNothingToCover
	}
	summary, call, err := chainSummaryText(ctx, history[:1+n], prev, env)
	if err != nil {
		return compaction.Record{}, 0, err
	}
	rec, err := compaction.NewRecordCovering(history, n, summary, compaction.TriggerAuto, "", time.Time{})
	if err != nil {
		return compaction.Record{}, 0, err
	}
	rec.Keep = compaction.Settings{}.KeepFor(env.Window)
	if prev != nil {
		rec.Floor = min(prev.Floor, n)
		rec.Elided = compaction.StillElided(history[1+n:], prev.Elided)
		rec.Deleted = compaction.StillElided(history[1+n:], prev.Deleted)
	}
	if ledger > 0 {
		rec.Ledger = compaction.HistoricalLedger(history[1+rec.Floor:1+n], "", ledger)
	}

	return rec, call, nil
}

// chainSummaryText is the summary of the covered history as the summary
// call reads it: with the latest record applied, so the previous summary
// is in it, as uah's and Codex's calls read the view. The cache key is the
// hash of that view, which for a first compaction is the covered items'
// hash. call is the call's input: the view and the prompt.
func chainSummaryText(ctx context.Context, covered []llm.Item, prev *compaction.Record, env Env) (string, int64, error) {
	s := env.Summaries
	view := covered
	if prev != nil {
		v, err := compaction.Apply(covered, *prev)
		if err != nil {
			return "", 0, fmt.Errorf("failed to apply the latest record to the summary's input: %w", err)
		}
		view = v
	}
	hash, err := compaction.Hash(view[min(1, len(view)):])
	if err != nil {
		return "", 0, err
	}
	text, err := s.Get(ctx, view, hash)
	if err != nil {
		return "", 0, err
	}
	if text == StubSummary {
		// Each round's summary differs, as a real one would, so the
		// prompt cache measure does not see one stub repeated.
		text += " " + hash[:12]
	}

	return text, env.Estimate.Tokens(view) + int64(compaction.ApproxTokens(compaction.Prompt)), nil
}
