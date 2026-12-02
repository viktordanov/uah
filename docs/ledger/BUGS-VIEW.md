# View of the ledger: bugs

Started 2026-12-02, last updated 2026-12-02. This view stays open for good. It holds the Bugs list: small fixes that wait, each removed when it is fixed. Bugs and small fixes get no ledger item; one that turns out to be a big effort becomes an item, and this view lists it.

Marks: `[done]` finished (on `main` unless the row names a branch) · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|
| B1 | Elision rewrites old tool outputs in place | `[run]` | Agent on `fix/compaction-bugs`; 164's pilot picks the default |
| B3 | The token estimate counts encrypted reasoning about 12× too high | `[run]` | Agent on `fix/compaction-bugs` |
| B2 | `input_transformations` is never read | `[run]` | Agent on `fix/compaction-bugs` |

No ledger item is open here. B1 to B3 are also in [COMPACTION-VIEW.md](COMPACTION-VIEW.md).

## Bugs

Small fixes waiting. Fix them directly; remove a line when it is fixed.

- **B1 · Elision rewrites old tool outputs in place.** On gpt-6.2-astra the server then drops every reasoning item after the first changed output (`response.completed.input_transformations`: `removed`, reason `prefix_mismatch`), so today's elision costs the model its recent reasoning. Deleting call and output pairs whole keeps it. Found by E1, 2026-12-02 (`tools/compactprobe`; [compaction strategies](../design/compaction-strategies.md#results)). Fix: elide by deleting whole items, at least on models where an edit drops reasoning (165 would say which).
- **B3 · The token estimate counts encrypted reasoning about 12× too high on gpt-6.2-astra.** E0, 2026-12-02: estimate against reported input 1.42 there, 0.9 on gpt-6-astra. It inflates the context meter and the checks that stop automatic compaction (163).
- **B2 · uah never reads the response's `input_transformations`,** so B1 was silent. Read it, and log or show a removal.
- **A compaction can stop early during a late tool result** (left open by 163, on `fix/compaction-developer`): a tool result that arrives during a compaction can stop automatic compaction early or cover a skill just mentioned. 1eaf99b2 (a late tool result after a compaction) changed only the evaluation's chain replay (`internal/compaction/evalrun`); whether the engine case is fixed was not checked.
- **A flaky test:** `TestTUI_CtrlEnterSendsTheQueue` timed out once in CI (1eaf812, 2026-09-29) waiting for the first model request; it passes 30 times alone and 6 times with the package on 2 CPUs locally. Look again if it recurs.
- **Run records carry no tokens from uagent:** `stream.SummaryFromDTO` reads only a run summary's metadata, not its token stats. uah works around it since v1.8.3 (`session.SummaryTokens` reads `summary.json` itself, item 120); the fix belongs in uagent and needs a release there.
- **`uah config` does not list `[agents]` yet.**
- **`apply_patch` on non-OpenAI providers is untested:** OpenRouter, Fireworks and Ollama get it as a freeform custom tool too (item 90), which those endpoints may not support. If one fails, give that provider no `apply_patch` (it edits through shell commands) rather than bringing back the function tool.
