# 165 · Design: one model profile

Built 2026-12-02 on `ledger/165-model-profile`. The how-to is in [internal/models/README.md, Model profiles](../../../internal/models/README.md#model-profiles).

## What is built

- `models.Profile`: the facts about one model family. `Family`, `Window` (from the catalog), `BytesPerToken`, `ReasoningRatio`, `EditsInPlace`, `ReplaysReasoning`.
- One table, `internal/models/profiles.go`, sorted by family. Each row has its source in a comment.
- `models.ProfileFor(model)` finds the row with the catalog's own matcher (`match` in `model.go`, which `Catalog.Metadata` now uses too): exact, then the longest family that starts the ID, then one simple namespace. No row: the default row.
- `Manager.Profile(model)` and `models.BundledProfile(model)` add the window from the catalog. The table holds no window, so the catalog stays the one source for windows.

The rows:

| Family | Edits in place | Earlier reasoning counted | Source |
| --- | --- | --- | --- |
| `""` (default) | yes | yes | What uah did before (Codex's estimate) |
| `gpt-` (newer OpenAI models, gpt-daybreak) | no | yes | Research Q4: "GPT-6.2 and later" |
| `gpt-4` (gpt-4o, gpt-4.1) | yes | yes | The default's values, kept out of `gpt-` |
| `gpt-5` (5 to 5.5) | yes (assumed) | no | Research Q4: `current_turn` |
| `gpt-5.6` | yes (assumed) | yes | Research Q4: `all_turns` |
| `gpt-6-` | yes (assumed) | yes (assumed) | Assumed as GPT-5.6 and GPT-6.1; Q4 does not name GPT-6 |
| `gpt-6.1` | yes (assumed) | yes | Research Q4 |
| `gpt-6.2` | no | yes | E1, measured |
| `gpt-oss` (open weights) | yes | yes | The default's values, kept out of `gpt-` |

`BytesPerToken` is 4 and `ReasoningRatio` is 1 on every row: Codex's estimate. Only E1 is measured by uah. "Assumed" edits in place come from Q4's "GPT-6.2 and later"; E1 tested gpt-6.2 alone.

## What reads it

- `compaction.EstimateTokens` reads the default row's `BytesPerToken`. It has no model, so it cannot read a model's row yet.
- `contextusage.Analyze` (`/context`) reads the row of the request's model.
- `compaction.DefaultContextWindow` is `models.DefaultWindow`.

Behavior does not change: every value a reader uses is the value it used before.

## What is not built

- **Counting reasoning from the reported tokens.** The owner's question was whether to estimate encrypted reasoning from its length or from the reasoning tokens reported for the response that made it. `llm.Reasoning` (uah-core v0.11.0) has no token count, so an estimator that sees only items cannot do the second. It needs the runner to keep the count on the item first.
- **Readers for `EditsInPlace`, `ReplaysReasoning`, and `ReasoningRatio`.** They are the B1 and B3 fixes on the Bugs list, built on `fix/compaction-bugs`. After both branches merge, their seams read the profile (below).
- **A per-model automatic limit.** The limit is 90% of the window for every model, as in Codex; no model needs another value now.

## Model checks in the code

A search for model IDs in the code (2026-12-02) found no branch on a model ID about tokens, windows, or edits. So nothing moved into the table except constants. The other checks stay where they are:

- Default models: `app.DefaultCodexModel`, `app.FallbackCodexModel`, `fallbackModels` (`internal/app/defaultmodel.go`), the openai provider's `DefaultModel` (`internal/engine/embedded/providers.go`), `review.CodexModel`.
- `agents.claudeModels` (`internal/agents/markdown.go`): Claude Code's model aliases in an agent file, ignored.
- `session.validateModel`: the syntax of a model name.
- `Manager.ApplyPatch` and `Manager.EffortUpdates`: by provider and catalog entry, not by ID.
- The effort mapping in `internal/engine/embedded/agent.go`: by effort, not by model.

Constants that are the same estimate in other places: `bytesPerToken` in `internal/compaction/keep.go` (`ApproxTokens`, Codex's text budget) and in `internal/review/prompt.go`; `imageBytes` and the reasoning formula (3/4, less 650) in `internal/compaction/estimate.go`; `baselineTokens` in `window.go`. They are Codex's formula, not facts about a model, so they stay.

## Wiring B1 and B3 after the merge

`fix/compaction-bugs` adds two seams in `internal/compaction`. After both branches are on one branch, replace the body of each with a profile read:

- The "edits in place are safe" seam: `return models.ProfileFor(model).EditsInPlace`.
- The per-model reasoning ratio: `return models.ProfileFor(model).ReasoningRatio`. Move the measured value for gpt-6.2 from the seam into the `gpt-6.2` row of `profiles.go`, with E0 as its source. Decide whether the `gpt-` row (gpt-6.3, gpt-7, gpt-daybreak) takes the same value: it is described as gpt-6.2, but it keeps 1 until someone changes it.

Expect one merge conflict: the loop in `compaction.EstimateTokens` (`estimate.go`), which this branch changed to `p.TokensForBytes(itemBytes(item))`. If B3 threads the model into the estimate, read `models.ProfileFor(model)` there instead of `models.DefaultProfile()`.

Then check that the `gpt-` row is wanted: after B1, it gives gpt-6.3, gpt-7, and gpt-daybreak deletes only. The `gpt-4` and `gpt-oss` rows keep older and open-weight GPT models out of it. `Manager.Profile` and `BundledProfile` have no caller yet; windows still go through `compaction.ContextWindow`.
