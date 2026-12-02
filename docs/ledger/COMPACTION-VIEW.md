# View of the ledger: compaction

Started 2026-12-02, last updated 2026-12-02. A view, not a second ledger: intent and progress stay in `LEDGER.md`, the text of B1 to B3 in `BUGS-VIEW.md`.

Marks: `[done]` finished (on `main` unless the row names a branch) · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|
| B1 | Elision rewrites old tool outputs in place (Bugs list) | `[next]` | Agent: delete whole items instead |
| B2 | `input_transformations` is never read (Bugs list) | `[next]` | Agent: with B1 |
| B3 | The token estimate counts encrypted reasoning about 12× too high (Bugs list) | `[next]` | Agent: after B1 |
| 165 | One model profile in the harness, [folder](165-model-profile/README.md) | `[later]` | Agent: after B1 to B3 |
| 164 | Compaction quality after many rounds, [folder](164-compaction-quality/README.md) | `[next]` | Agent: the pilot, about 60 calls |
| 163 | Compaction after every command on gpt-6.2-astra | `[done]` | Nothing: on `fix/compaction-developer` (1eaf08ea), not on `main` |

## 164 · Compaction quality

On `feat/compaction-strategy` (1eaf20aa): `compaction.Strategy` and the chained replay; E0 and E1 done ([results](../design/compaction-strategies.md#results)).

- `[next]` The pilot: about 60 real gpt-6.2-astra calls, to check the test tree.
- `[later]` The test tree: six sessions and their cut points, strategies with real summaries, probes P1 to P5, each asked twice, a blind judge.
- `[later]` The hybrid strategies (whole-item deletes, pinned user words, no summary of a summary), after B1.
- Read: [164-compaction-quality/](164-compaction-quality/README.md).

## Order (from Claude)

B1 and B2 first: elision silently costs every long gpt-6.2-astra session its recent reasoning. Then B3, which skews the meter and the stop checks. Then 165, so the fixes read one profile instead of scattered model checks. 164's pilot only measures, so it can run beside track A; its hybrids come after B1, whose fix they share.
