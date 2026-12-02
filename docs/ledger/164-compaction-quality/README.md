# 164 · Compaction quality after many rounds

The folder of ledger item 164 ([LEDGER.md](../LEDGER.md#164--compaction-quality-after-many-rounds), [COMPACTION-VIEW.md](../COMPACTION-VIEW.md)).

- [research.md](research.md): the outside research report (2026-12-02): how Claude Code, the Claude API and Codex compact, ten strategies ranked by evidence, and the open questions. Hypotheses H1 to H14 come from it.
- [Compaction strategies](../../design/compaction-strategies.md): the design, the harness, the hypotheses, the decision rules, and the results (E0, E1). It stays in `docs/design/` because it outlives the item.

- [test-tree.md](test-tree.md): the test tree for the real-call runs: method, cases, strategies, probes with their references and expectations, validity checks, and the budget. Draft for the owner's review.
- [pilot-plan.json](pilot-plan.json): the pilot's plan for `uah compaction probe` (the runner is described in [Measuring compaction](../../../internal/compaction/README.md#probes-with-real-calls)).
- [full-plan.json](full-plan.json): the full run's plan: c28a8447, ddafa339 and 04f2d8c1, each on its own model, at rounds 1, 3 and 6 or the last round reached; strategies S0, S00, S1a, S1b, S3 and S5 (Claude Code's shape).

- [pilot-report.md](pilot-report.md): the pilot's numbers (2026-12-02): 13 cuts, 258 calls, then 109 more to rescore P2 to P5; scores per cut and probe, the provider's input changes, and the validity checks.
- [pilot-plan.json](pilot-plan.json): the pilot's plan.
- [full-report.md](full-report.md): the full run's numbers (2026-12-03): 3 gpt-6-astra sessions, rounds 1 to 6, S1a, S1b, S3 and S5 against the ceiling and floor, 773 calls.
- [full-plan.json](full-plan.json): the full run's plan.

Later reports go here.
