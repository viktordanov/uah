# View of the ledger: bugs

Started 2026-12-02, last updated 2026-12-02. This view stays open for good. It holds the Bugs list: small fixes that wait, each removed when it is fixed. Bugs and small fixes get no ledger item; one that turns out to be a big effort becomes an item, and this view lists it.

Marks: `[done]` finished (on `main` unless the row names a branch) · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|

No ledger item is open here. B1 was closed as model behavior (see 164's `b1-live.md`); B2 to B6 were fixed on `feat/compaction-strategy` (1eafaaea, 1eaf1f7a, 1eaf0e40, 1eaf036d, 1eaf32c7, 1eaf309a, 1eaf2020).

## Bugs

Small fixes waiting. Fix them directly; remove a line when it is fixed.

- **A child spawned by a live run gets a permission mode that waits for the next run at once** (found by 167, 2026-12-12; older than 167): `internal/agents/manager.go` reads `live.Mode`, so after a read-only to workspace switch made while the run started, a new subagent can write while its parent still waits. Give children the mode the run took.
- **`TestLoopSetsMouseAndTitleAndRestoresThem` is flaky** under load (a 5 s wait; seen twice, 2026-12-03 and 2026-12-12).

- **The new-setting notice names a setting the user already set** (seen 2026-12-03 with `[questions] subagents = true` in the config): it should skip keys the user file sets.
- **A question that appears while the user types takes the next Enter or digit as its answer** (main and subagent questions alike); it could wait until the composer is empty.
- **A ctrl+g editor result can land in a question's answer** (review P2, 2026-12-03), and **a parked draft loses its cursor and undo** (P3).
- **Two rare agent-view races** (v1.20.0 review P2s): a question's result is routed by the agent asking now, not by the draft that asked (ctrl+o, then skip, mid-load); a pending agent watch can survive a session switch. Also, the transcript's agent list (`compact.go`'s `agentLines`) shows an agent's first nickname, not its latest.

- **The compaction lab's smaller review findings** (review round 2 of `feat/compaction-strategy`, 2026-12-03; lab only, no user effect): remote retries not charged to `max_calls`; concurrent identical remote requests not coalesced; the summary cache key lacks the effort; S2 trims with the default reasoning estimate; the replay's still-full stop is not the engine's 95% rule; remote probe sizes price the placeholder; the lab's remote switcher drops effort updates; V1's effort check is loose; scratch paths in the remote cache key; one tool count for the whole replay; the chain report misses strategy summaries' counters. Round 3 added: `calls.count` is not safe across two runs of one plan; overlapping session prefixes in a plan resolve in random order; probe sessions don't copy pasted-image blobs; the E6 checker doesn't parse the `## Unreleased` section; and, in the engine (P3), two byte-identical messages pasting the same image can swap IDs when the older is dropped.

- **A compaction can stop early during a late tool result** (left open by 163, on `fix/compaction-developer`): a tool result that arrives during a compaction can stop automatic compaction early or cover a skill just mentioned. 1eaf99b2 (a late tool result after a compaction) changed only the evaluation's chain replay (`internal/compaction/evalrun`); whether the engine case is fixed was not checked.
- **A flaky test:** `TestTUI_CtrlEnterSendsTheQueue` timed out once in CI (1eaf812, 2026-09-29) waiting for the first model request; it passes 30 times alone and 6 times with the package on 2 CPUs locally. Look again if it recurs.
- **Run records carry no tokens from uagent:** `stream.SummaryFromDTO` reads only a run summary's metadata, not its token stats. uah works around it since v1.8.3 (`session.SummaryTokens` reads `summary.json` itself, item 120); the fix belongs in uagent and needs a release there.
- **`uah config` does not list `[agents]` yet.**
- **`apply_patch` on non-OpenAI providers is untested:** OpenRouter, Fireworks and Ollama get it as a freeform custom tool too (item 90), which those endpoints may not support. If one fails, give that provider no `apply_patch` (it edits through shell commands) rather than bringing back the function tool.
