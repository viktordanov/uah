package evalrun

import (
	"context"
	"errors"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// The probes' own chained strategies. S1a and S1b are what a session on
// openai-codex does today; S3 is Codex's local compaction with Codex's
// prompt.
const (
	ProductionStub   = "uah automatic (remote)"
	ProductionDelete = "uah automatic (delete, remote)"
	CodexLocal       = "codex local (Codex's prompt)"
)

// probeChains are the chained strategies a probe can name: the chained
// replay's (S4 and S5 among them), the real remote compaction, and the
// probes' own. S1b's is
// there once this branch has elision that deletes whole calls
// (deleteElision).
func probeChains() []Chained {
	all := append(ChainStrategies(), RemoteChained(),
		Chained{Name: ProductionStub, Compactor: chainProduction(stubbing(compaction.DefaultElision))},
		Chained{Name: CodexLocal, Compactor: chainSummary(false), Prompt: compaction.CodexPrompt})
	if rules, ok := deleteElision(compaction.DefaultElision); ok {
		all = append(all, Chained{Name: ProductionDelete, Compactor: chainProduction(rules)})
	}

	return all
}

// chainProduction is uah's automatic compaction as a session on
// openai-codex runs it: compaction.Automatic with uah's default settings,
// the elision rules given, and the provider's remote compaction, so it
// elides first, then asks the provider; the local summary (with the
// ledger, keeping the last calls) runs only when the remote call fails, as
// in the engine.
func chainProduction(rules compaction.Elision) CompactorFunc {
	return func(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
		if env.Remote == nil {
			return compaction.Record{}, 0, errors.New("uah's automatic compaction on openai-codex needs the provider's remote compaction")
		}
		var local int64
		settings := compaction.Settings{Percent: compaction.DefaultAutoPercent, Elision: rules, KeepCalls: compaction.DefaultKeepCalls, Remote: true}
		rec, err := compaction.Automatic{}.Compact(ctx, compaction.Request{Input: history, Latest: prev, Trigger: compaction.TriggerAuto, Start: time.Now()}, compaction.Env{
			Window: env.Window, Limit: env.Limit, Settings: settings, Model: env.Estimate.Model, Remote: env.Remote(history, prev),
			Reasoned: env.Estimate.Reasoned, Tools: env.Estimate.Tools,
			Summarize: func(ctx context.Context, view []llm.Item) (compaction.Summary, error) {
				text, call, err := chainSummaryText(ctx, view, nil, env) // the view has the latest record applied

				local = call

				return compaction.Summary{Text: text}, err
			},
		})
		if errors.Is(err, compaction.ErrNothingToCompact) {
			return compaction.Record{}, 0, errNothingToCover
		}
		if err != nil || rec.Stats == nil {
			return rec, 0, err
		}
		switch rec.Stats.Strategy {
		case compaction.StrategyRemote:
			return rec, max(rec.Stats.Call.Input, 1), nil
		case compaction.StrategyLocal:
			return rec, local, nil
		}

		return rec, 0, nil
	}
}
