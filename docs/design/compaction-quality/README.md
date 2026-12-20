# 164 · Compaction quality after many rounds

Item 164 closed on 2026-12-04. The full run favored uah’s existing strategy in later rounds. S4 cost more and scored worse. S1c improved the probe result with a 4,000-token ledger at about 900 extra tokens. Both E6 arms passed all 12 runs across four tasks. The [shipped limit](../../../internal/compaction/ledger.go) rose to 8,000 tokens in v1.19.0 (`1eaf8461`). The 4,000-token trial did not measure that exact default.

## Fixes behind the comparison

B1 was model behavior. All nine runs across three tasks passed in each arm of the [live test](b1-live.md). B2–B4 restored input transformation warnings, reasoning estimates and tool counts (`1eafaaea`, `1eaf1f7a`, `1eaf0e40`, `1eaf036d`). B3’s fallback used 32 encrypted bytes per reasoning token on gpt-6.2-astra. The [model profiles](../model-profile.md) now own those differences. B5 refreshed the catalog (`1eaf309a`). B6 kept pasted image IDs stable (`1eaf2020`).

[Tool outcomes](../../../internal/engine/embedded/toolfacts_test.go) later covered late results by job ID (173). [Checkpoint resume](../state.md#checkpoint-resume) and [background summaries](../192-runtime-integration/results.md#background-compaction) have separate controls.

## Studies and raw results

- [research.md](research.md): the outside research report (2026-12-02): how Claude Code, the Claude API and Codex compact, ten strategies ranked by evidence, and the open questions. Hypotheses H1 to H14 come from it.
- [Compaction strategies](../compaction-strategies.md): the design, the harness, the hypotheses, the decision rules, and the results (E0, E1).

- [test-tree.md](test-tree.md): the test tree for the real-call runs: method, cases, strategies, probes with their references and expectations, validity checks, and the budget. Approved for that study.
- [pilot-plan.json](pilot-plan.json): the pilot's plan for `uah compaction probe` (the runner is described in [Measuring compaction](../../../internal/compaction/README.md#probes-with-real-calls)).
- [full-plan.json](full-plan.json): the full run's plan: c28a8447, ddafa339 and 04f2d8c1, each on its own model, at rounds 1, 3 and 6 or the last round reached; strategies S0, S00, S1a, S1b, S3 and S5 (Claude Code's shape).
- [full-s4-plan.json](full-s4-plan.json): the same cases and models for S4 alone, uah's hybrid ([The hybrid strategy](../../../internal/compaction/README.md#the-hybrid-strategy)), at most 250 calls, in its own run folder (`full-s4`).
- [full-s1c-plan.json](full-s1c-plan.json): the same cases and models for S1c alone, the 2026-12-03 baseline (S1a) with the ledger capped at 4,000 tokens instead of 850, at most 250 calls, in its own run folder (`full-s1c`).
- [s4-offline.md](s4-offline.md): S4 against uah automatic, the Codex summary and S5 in the chained replay on the six sessions, with stub summaries, and V1 for S4's cuts (2026-12-03).

- [pilot-report.md](pilot-report.md): the pilot's numbers (2026-12-02): 13 cuts, 258 calls, then 109 more to rescore P2 to P5; scores per cut and probe, the provider's input changes, and the validity checks.

- [full-report.md](full-report.md): the full run's numbers (2026-12-03): 3 gpt-6-astra sessions, rounds 1 to 6, S1a, S1b, S3 and S5 against the ceiling and floor, 773 calls.
- [s4-report.md](s4-report.md), [s1c-report.md](s1c-report.md): the live runs of S4 (hybrid) and S1c (S1a with a 4k ledger) on the full run's sessions (2026-12-03).

- [e6.md](e6.md): E6, S1c against the 850-token baseline on four agentbench chat tasks with rules given only in the conversation, 24 live runs at a 40,000-token limit (2026-12-03).

- [b1-live.md](b1-live.md): the live A/B of elision's shape on gpt-6.2-astra (B1, 2026-12-02): `delete` removed no fewer reasoning items than `stub`, so the default stays `stub`; a smoke of response-atomic delete (2026-12-03) dropped the later reasoning too, so no elision shape fixes B1 on gpt-6.2.

The study used approved inputs. Repeating a live run needs its own scope and budget.
