# View of the ledger: bugs

Started 2026-12-02, last updated 2026-12-02. This view stays open for good. It holds the Bugs list: small fixes that wait, each removed when it is fixed. Bugs and small fixes get no ledger item; one that turns out to be a big effort becomes an item, and this view lists it.

Marks: `[done]` finished (on `main` unless the row names a branch) · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|

No ledger item is open here. B1 was closed as model behavior (see 164's `b1-live.md`); B2 to B6 were fixed on `feat/compaction-strategy` (1eafaaea, 1eaf1f7a, 1eaf0e40, 1eaf036d, 1eaf32c7, 1eaf309a, 1eaf2020).

## Bugs

Small fixes waiting. Fix them directly; remove a line when it is fixed.

- **A compaction can stop early during a late tool result** (left open by 163, on `fix/compaction-developer`): a tool result that arrives during a compaction can stop automatic compaction early or cover a skill just mentioned. 1eaf99b2 (a late tool result after a compaction) changed only the evaluation's chain replay (`internal/compaction/evalrun`); whether the engine case is fixed was not checked.
- **A flaky test:** `TestTUI_CtrlEnterSendsTheQueue` timed out once in CI (1eaf812, 2026-09-29) waiting for the first model request; it passes 30 times alone and 6 times with the package on 2 CPUs locally. Look again if it recurs.
- **Run records carry no tokens from uagent:** `stream.SummaryFromDTO` reads only a run summary's metadata, not its token stats. uah works around it since v1.8.3 (`session.SummaryTokens` reads `summary.json` itself, item 120); the fix belongs in uagent and needs a release there.
- **`uah config` does not list `[agents]` yet.**
- **`apply_patch` on non-OpenAI providers is untested:** OpenRouter, Fireworks and Ollama get it as a freeform custom tool too (item 90), which those endpoints may not support. If one fails, give that provider no `apply_patch` (it edits through shell commands) rather than bringing back the function tool.
