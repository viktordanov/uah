# 164 · Compaction quality after many rounds

The folder of ledger item 164 ([LEDGER.md](../LEDGER.md#164--compaction-quality-after-many-rounds), [COMPACTION-VIEW.md](../COMPACTION-VIEW.md)).

- [research.md](research.md): the outside research report (2026-12-02): how Claude Code, the Claude API and Codex compact, ten strategies ranked by evidence, and the open questions. Hypotheses H1 to H14 come from it.
- [Compaction strategies](../../design/compaction-strategies.md): the design, the harness, the hypotheses, the decision rules, and the results (E0, E1). It stays in `docs/design/` because it outlives the item.

- [test-tree.md](test-tree.md): the test tree for the real-call runs: method, cases, strategies, probes with their references and expectations, validity checks, and the budget. Draft for the owner's review.

The pilot's results and later reports go here.

- [b1-live.md](b1-live.md): the live A/B of elision's shape on gpt-6.2-astra (B1, 2026-12-02): `delete` removed no fewer reasoning items than `stub`, so the default stays `stub`; a smoke of response-atomic delete (2026-12-03) dropped the later reasoning too, so no elision shape fixes B1 on gpt-6.2.
