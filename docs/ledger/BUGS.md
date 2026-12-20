# Waiting fixes and reports

Use a synthetic reproduction. Keep unverified reports distinct from behavior observed on the current revision. The [ledger](LEDGER.md) tracks larger efforts. Earlier B1–B6 outcomes live with the [compaction evidence](../design/compaction-quality/README.md#fixes-behind-the-comparison).

## Storage and model accounting

- [Issue #26](https://github.com/viktordanov/uah/issues/26) reports repeated per-item usage in session and event logs, including 349 MB of raw usage in one 367.5 MB history. The size is the reporter’s observation. Reproduce growth in both logs with generated input. [Core v0.16.0](https://github.com/viktordanov/uah-core/blob/v0.16.0/harness/llm/responsesapi/response.go#L28) retains raw usage. UAH [reads](../../internal/compaction/estimate.go) `attribution.request_fields.tools.input_tokens` during [resume](../../internal/engine/embedded/resume.go) and [compaction](../../internal/engine/embedded/compact.go). Compare omitting `attribution.items` with filtering at persistence, preserving [tool counts](../../internal/compaction/estimate_test.go), provider behavior and old-log replay. Retention of large operation captures is a separate question.
- [Core’s summary reader](https://github.com/viktordanov/uah-core/blob/v0.16.0/run/stream/serialization.go#L278) deliberately restores metadata without stats. [Session summaries](../../internal/session/README.md#files-and-history) recover usage from `summary.json` (120). Verify parity before removing this workaround. Any shared change belongs in uah-core.

## Display and interaction

- [New settings](../../cmd/uah/tui.go) compares keys with [seen keys](../../internal/config/newsettings.go). Verify the notice skips a key already in the user file, for example `[questions] subagents = true`.
- A question arriving mid-draft can consume Enter or a digit. Reproduce for parent and child. An answer must be deliberate. Check a [Ctrl+G return](../../internal/tui/state/editor.go) during a question and restoration of the parked cursor and undo history.
- Recheck agent switching during a question (Ctrl+O, then skip while loading) and a pending watch across a session switch. [Existing tests](../../internal/tui/bubble/agentview_internal_test.go) cover parked text and reopened watches. Those two timings remain unverified. [Agent updates](../../internal/tui/state/agents.go) set the name on insertion. Check a rename in the [transcript](../../internal/tui/render/compact.go).
- [`uah config`](../../internal/app/explain_files.go) already lists `agents.max_concurrent_threads_per_session`. Compare the other [agent settings](../../internal/app/agents.go) against the displayed sources.
- [Send the queue now](../../internal/tui/bubble/steer_test.go) includes the old `TestTUI_CtrlEnterSendsTheQueue` case. It timed out once in CI (`1eaf812`), then passed 30 isolated and six package runs locally. Investigate only if it recurs.
- [Patch selection](../../internal/models/manager.go) depends on metadata outside OpenAI. [The Ollama fallback test](../../internal/models/manager_test.go) rejects an unknown model. Actual OpenRouter, Fireworks and Ollama support for the freeform tool is unverified. The original fallback was to omit unsupported tools and edit via shell.

## Compaction experiments

These are unverified findings from the 2026-12-03 [lab](../../internal/compaction/README.md#probes-with-real-calls) reviews. Recheck before relying on a new comparison.

- Budget and cache. Check retry charges against `max_calls`, concurrent identical requests, effort and scratch paths in cache keys, effort updates on remote switches and overlapping `calls.count` writers.
- Replay. Check S2 reasoning estimates, the still-full stop versus the engine’s 95% rule, placeholder pricing, V1 effort checks, per-turn tool counts, missing strategy-summary counters and ambiguous session prefixes.
- Fixtures. Verify pasted image blobs are present and E6 reads only the intended `## Unreleased` section. In the engine, check whether two byte-identical messages with the same pasted image exchange IDs when the older one drops.
