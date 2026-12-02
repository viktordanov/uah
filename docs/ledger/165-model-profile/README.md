# 165 · One model profile in the harness

The folder of ledger item 165 ([LEDGER.md](../LEDGER.md#165--one-model-profile-in-the-harness), [COMPACTION-VIEW.md](../COMPACTION-VIEW.md)).

The owner wants how each model behaves handled in one place, so that changes over time are "more central and easy to follow". **(from Claude)** One profile per model in `internal/models`: the window, how tokens are counted (reasoning included), whether in-place edits of the history are safe or only whole-item deletes, and whether old reasoning is replayed; the estimator, elision and compaction read it.

The evidence so far:

- E1, in [Compaction strategies, Results](../../design/compaction-strategies.md#results): on gpt-6.2-astra an output edited in place makes the server drop every later reasoning item (Bugs list B1).
- E0, recorded in the ledger (item 164) and not yet in the design record: the token estimate against the reported input is 1.42 on gpt-6.2-astra and 0.9 on gpt-6-astra (Bugs list B3).

Built on `ledger/165-model-profile`: the table, its lookup, and two readers; see [design.md](design.md). Designs and results go here.
