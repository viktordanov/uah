# One model profile: design

Status: built 2026-12-02 for ledger item 165, released in v1.19.0. The how-to is in [internal/models/README.md, Model profiles](../../internal/models/README.md#model-profiles).

## What is built

- `models.Profile`: the facts about one model family. `Family`, `Window` (from the catalog), `BytesPerToken`, `ReasoningBytesPerToken`, `EditsInPlace`, `ReplaysReasoning`.
- One table, `internal/models/profiles.go`, sorted by family. Each row has its source in a comment.
- `models.ProfileFor(model)` finds the row with the catalog's own matcher (`match` in `model.go`, which `Catalog.Metadata` now uses too): exact, then the longest family that starts the ID, then one simple namespace. No row: the default row.
- `Manager.Profile(model)` and `models.BundledProfile(model)` add the window from the catalog. The table holds no window, so the catalog stays the one source for windows.

The rows:

| Family | Edits in place | Earlier reasoning counted | Reasoning bytes a token | Source |
| --- | --- | --- | --- | --- |
| `""` (default) | yes | yes | 0 (Codex's) | What uah did before |
| `gpt-` (gpt-6.4, gpt-6.10, gpt-7) | no | yes | 32 | Q4: "GPT-6.2 and later"; B3 |
| `gpt-4` (gpt-4o, gpt-4.1) | yes | yes | 0 | The default's values, kept out of `gpt-` |
| `gpt-5` (5 to 5.5) | yes (assumed) | no | 0 | Q4: `current_turn` |
| `gpt-5.6` | yes (assumed) | yes | 0 | Q4: `all_turns` |
| `gpt-6-` | yes (assumed) | yes (assumed) | 0 | Assumed as GPT-5.6 and GPT-6.1; Q4 does not name GPT-6 |
| `gpt-6.1-` | yes (assumed) | yes | 0 | Q4 |
| `gpt-6.2` | no | yes | 32 | E1, measured; B3 (median per-item attribution, owner's sessions) |
| `gpt-6.3` | no | yes | 32 | E1 repeated on gpt-6.3-astra ([item 167](../ledger/167-gpt-6-3/README.md)); 32 is B3's, too few items to measure |
| `gpt-daybreak` | yes | yes | 0 | Generation not known; the default's values, as fix/compaction-bugs had them |
| `gpt-oss` (open weights) | yes | yes | 0 | The default's values, kept out of `gpt-` |

`BytesPerToken` is 4 on every row: Codex's estimate. The estimate of a reasoning item uses the reasoning tokens its response reported first (`compaction.Estimator`, from the B3 fix); `ReasoningBytesPerToken` is only the fallback for an item without them, and 0 there keeps Codex's formula. Only E1 is measured by uah. "Assumed" edits in place come from Q4's "GPT-6.2 and later"; E1 tested gpt-6.2, and item 167 repeated it on gpt-6.3.

## What reads it

- `compaction.EstimateTokens` reads the default row's `BytesPerToken`. It has no model, so it cannot read a model's row yet.
- `contextusage.Analyze` (`/context`) reads the row of the request's model.
- `compaction.DefaultContextWindow` is `models.DefaultWindow`.

Behavior does not change: every value a reader uses is the value it used before.

## What is not built

- **Counting reasoning from the reported tokens.** `llm.Reasoning` (uah-core v0.11.0) has no token count, so the profile cannot say "use the reported tokens" by itself. The B3 fix does it for every model: `compaction.Estimator` takes the reasoning tokens each response reported from the session store, and uses `ReasoningBytesPerToken` only for an item without them.
- **Readers for `EditsInPlace`, `ReplaysReasoning`, and `ReasoningBytesPerToken`.** They are the B1 and B3 fixes on the Bugs list, built on `fix/compaction-bugs`. After both branches merge, their seams read the profile (below).
- **A per-model automatic limit.** The limit is 90% of the window for every model, as in Codex; no model needs another value now.

## Model checks in the code

A search for model IDs in the code (2026-12-02) found no branch on a model ID about tokens, windows, or edits. So nothing moved into the table except constants. The other checks stay where they are:

- Default models: `app.DefaultCodexModel`, `app.PreviousCodexModel`, `app.FallbackCodexModel`, `codexFallbacks`, `fallbackModels` (`internal/app/defaultmodel.go`), the openai provider's `DefaultModel` (`internal/engine/embedded/providers.go`), `review.CodexModel`.
- `agents.claudeModels` (`internal/agents/markdown.go`): Claude Code's model aliases in an agent file, ignored.
- `session.validateModel`: the syntax of a model name.
- `Manager.ApplyPatch` and `Manager.EffortUpdates`: by provider and catalog entry, not by ID.
- The effort mapping in `internal/engine/embedded/agent.go`: by effort, not by model.

Constants that are the same estimate in other places: `bytesPerToken` in `internal/compaction/keep.go` (`ApproxTokens`, Codex's text budget) and in `internal/review/prompt.go`; `imageBytes` and the reasoning formula (3/4, less 650) in `internal/compaction/estimate.go`; `baselineTokens` in `window.go`. They are Codex's formula, not facts about a model, so they stay.

## Wiring B1 and B3 after the merge

`fix/compaction-bugs` (1eaf47c8, 1eaf0e40) has the two seams in `internal/compaction/models.go`, each marked "Item 165 replaces this function". After both branches are on one branch:

1. `EditsInPlaceSafe(model string) bool` becomes `return models.ProfileFor(model).EditsInPlace`. Only `Elision.ShapeFor` with `ShapeAuto` calls it; the default shape is `ShapeStub`.
2. `ReasoningBytesPerToken(model string) float64` becomes `return models.ProfileFor(model).ReasoningBytesPerToken`. It is the fallback of `compaction.Estimator` for an item whose response's reasoning tokens are not known.
3. Delete `gptAtLeast` and the rest of `models.go` if nothing else uses it.
4. Resolve the one expected conflict: the loop in `compaction.EstimateTokens` (`estimate.go`), which this branch changed to `p.TokensForBytes(itemBytes(item))` with the default profile.

`TestProfileFor_AnswersAsTheCompactionSeamsDid` holds the seams' answers, so the swap changes no behavior for these IDs. The profile differs from `gptAtLeast` only for IDs no catalog lists: a bare `gpt-6` or `gpt-6.1` (the profile: the `gpt-` row) and a namespace deeper than one level (the profile: the default row).
