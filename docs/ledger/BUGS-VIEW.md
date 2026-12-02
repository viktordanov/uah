# View of the ledger: bugs

Started 2026-12-02, last updated 2026-12-02. This view stays open for good. It holds the Bugs list: small fixes that wait, each removed when it is fixed. Bugs and small fixes get no ledger item; one that turns out to be a big effort becomes an item, and this view lists it.

Marks: `[done]` finished (on `main` unless the row names a branch) · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|
| B1 | Elision rewrites old tool outputs in place | `[later]` | 164's pilot: the delete shape is built (1eaf47c8); the default waits |
| B5 | The bundled model list lacks gpt-6.2-astra | `[next]` | Agent: add it, check the other current models |
| B6 | Pasted-image calls are named by request position | `[next]` | Agent: verify in production, then name them stably |

No ledger item is open here. B1 is also in [COMPACTION-VIEW.md](COMPACTION-VIEW.md); B2 to B4 were fixed on `feat/compaction-strategy` (1eafaaea, 1eaf1f7a, 1eaf0e40, 1eaf036d, 1eaf32c7).

## Bugs

Small fixes waiting. Fix them directly; remove a line when it is fixed.

- **B1 · Elision rewrites old tool outputs in place.** The delete shape is built (1eaf47c8, `Elision.Shape`); the default stays the stub until 164's pilot. On gpt-6.2-astra the server then drops every reasoning item after the first changed output (`response.completed.input_transformations`: `removed`, reason `prefix_mismatch`), so today's elision costs the model its recent reasoning. Deleting call and output pairs whole keeps it. Found by E1, 2026-12-02 (`tools/compactprobe`; [compaction strategies](../design/compaction-strategies.md#results)). Fix: elide by deleting whole items, at least on models where an edit drops reasoning (165 would say which).
- **B5 · uah's bundled model list has no gpt-6.2-astra.** Found by 164's probe runner, 2026-12-02 (1eaf7d5e): with no cached provider list (a fresh state), the engine treats the model as unknown and sends none of a session's effort updates.
- **B6 · Pasted images become `ViewImage` calls named by their message's position in the request,** so a compaction renames them (found by 164's probe runner, 2026-12-02). If production does this too, every compaction changes the request prefix of a session with pasted images (a cache miss, and on gpt-6.2 dropped reasoning, as B1). Not yet checked in production.
- **A compaction can stop early during a late tool result** (left open by 163, on `fix/compaction-developer`): a tool result that arrives during a compaction can stop automatic compaction early or cover a skill just mentioned. 1eaf99b2 (a late tool result after a compaction) changed only the evaluation's chain replay (`internal/compaction/evalrun`); whether the engine case is fixed was not checked.
- **A flaky test:** `TestTUI_CtrlEnterSendsTheQueue` timed out once in CI (1eaf812, 2026-09-29) waiting for the first model request; it passes 30 times alone and 6 times with the package on 2 CPUs locally. Look again if it recurs.
- **Run records carry no tokens from uagent:** `stream.SummaryFromDTO` reads only a run summary's metadata, not its token stats. uah works around it since v1.8.3 (`session.SummaryTokens` reads `summary.json` itself, item 120); the fix belongs in uagent and needs a release there.
- **`uah config` does not list `[agents]` yet.**
- **`apply_patch` on non-OpenAI providers is untested:** OpenRouter, Fireworks and Ollama get it as a freeform custom tool too (item 90), which those endpoints may not support. If one fails, give that provider no `apply_patch` (it edits through shell commands) rather than bringing back the function tool.
