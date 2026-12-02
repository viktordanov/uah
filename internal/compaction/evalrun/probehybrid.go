package evalrun

import (
	"context"
	"errors"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// UahHybrid is S4, uah's hybrid strategy (compaction.Hybrid): the user's
// words pinned oldest first, a summary log written from the raw history
// only, the state and the attempts that failed from all the raw covered
// items, the skills loaded again, and the last calls verbatim. Its
// summaries use compaction.HybridPrompt.
const UahHybrid = "uah hybrid"

// hybridChained is S4 as a Chained strategy.
func hybridChained() Chained {
	return Chained{Name: UahHybrid, Compactor: CompactorFunc(chainHybrid), Prompt: compaction.HybridPrompt}
}

// chainHybrid runs compaction.Hybrid with uah's defaults, the files shell
// commands write (ShellChanged) among the changed files, and the replay's
// summaries; call is the input of all its summary calls.
func chainHybrid(ctx context.Context, history []llm.Item, prev *compaction.Record, env Env) (compaction.Record, int64, error) {
	var call int64
	rec, err := compaction.Hybrid{ShellChanged: ShellChanged}.Compact(ctx, compaction.Request{Input: history, Latest: prev, Trigger: compaction.TriggerAuto, Start: time.Now()}, compaction.Env{
		Window: env.Window, Limit: env.Limit, Model: env.Estimate.Model, Reasoned: env.Estimate.Reasoned, Tools: env.Estimate.Tools,
		Summarize: func(ctx context.Context, view []llm.Item) (compaction.Summary, error) {
			text, input, err := chainSummaryText(ctx, view, nil, env) // the view is raw: no record applies
			call += input

			return compaction.Summary{Text: text}, err
		},
	})
	if errors.Is(err, compaction.ErrNothingToCompact) {
		return compaction.Record{}, 0, errNothingToCover
	}

	return rec, call, err
}
