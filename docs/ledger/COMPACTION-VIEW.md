# View of the ledger: compaction

Started 2026-12-02, last updated 2026-12-02. This is a view, not a second ledger: `LEDGER.md` stays the record of intent and progress, and `BUGS-VIEW.md` holds the text of A1 to A3. This file shows, for the items below, where each stands, what waits for the owner and what to read. It is updated with every ledger commit that touches these items.

The owner agreed on 2026-12-02 to three tracks: A, the bugs that E0 and E1 found; B, one model profile (165); C, compaction quality measured with real calls (164).

Marks: `[done]` finished (on `main` unless the row names a branch) · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|
| A1 | Elision rewrites old tool outputs in place (Bugs list) | `[next]` | Agent: delete whole items instead |
| A3 | `input_transformations` is never read (Bugs list) | `[next]` | Agent: with A1 |
| A2 | The token estimate counts encrypted reasoning about 12× too high (Bugs list) | `[next]` | Agent: after A1 |
| 165 | One model profile in the harness (track B) | `[later]` | Build after A1 to A3 |
| 164 | Compaction quality after many rounds (track C) | `[next]` | Agent: the pilot, about 60 calls |
| 163 | Compaction after every command on gpt-6.2-astra | `[done]` | Nothing: on `fix/compaction-developer` (1eaf08ea), not on `main` |

## Track A: the bugs

- **A1.** E1 (2026-12-02, gpt-6.2-astra, 12 requests, `tools/compactprobe`): a small history of three tool calls, each followed by two reasoning items, sent four ways. Input tokens, cached, and the reasoning items counted:

  | Request | Input | Cached | Reasoning counted |
  |---|---|---|---|
  | Control, unchanged | 3,378 | 2,304 | 518 + 107 |
  | Outputs stubbed in place (today's elision) | 755 | 0 | 0 + 0 |
  | Call and output pairs deleted whole | 1,209 | 0 | 518 + 107 |
  | Reasoning before the latest user message deleted | 2,753 | 2,304 | none sent |

  The stubbed request's `input_transformations` lists both reasoning items as `removed` (`prefix_mismatch`). Not checked: a single edit, the reasoning before an edit, the WebSocket transport.
- **A2.** E0 (2026-12-02): estimate against reported input 1.42 on gpt-6.2-astra, 0.9 on gpt-6-astra. Old reasoning items count as input at about one token per reasoning token (E1(a): 625 for 623).
- **A3.** Nothing in uah reads `input_transformations`; reading it would have shown A1 at once.

## 164 · Compaction quality

Built on `feat/compaction-strategy` (1eaf20aa): `compaction.Strategy` with `Automatic` as the default, and the chained replay (`uah compaction eval --chain`). E0 checked the harness: the capture keeps effort updates and every recorded compaction reproduces (1eaf41a5, 1eaf99b2).

- `[next]` **The pilot:** about 60 real gpt-6.2-astra calls, to check the test tree before the full run.
- `[later]` **The test tree:** cases (the six approved sessions in `~/.uah/cache/compaction-lab` and their cut points), then strategies with real summaries, then probes P1 the goal, P2 the constraints, P3 the state, P4 the files, P5 the next step; each probe answered twice and graded by a blind judge.
- `[later]` **The hybrid strategies:** whole-item deletes, pinned user words, no summary of a summary (hypotheses H1 to H14).
- Done when: one strategy beats uah automatic and Codex remote on probe quality at round 3 and later, with no more tokens after and no more compactions per session, and it is the default behind `compaction.Strategy`.
- Read: [compaction strategies](../design/compaction-strategies.md) ("Hypotheses", "Measures and decision rules", "Results").

## 165 · The model profile

Nothing built. A1 and A2 are the cases a profile answers: whether a model takes in-place edits, and how it counts reasoning tokens. Read the item's intent in [LEDGER.md](LEDGER.md#165--one-model-profile-in-the-harness-track-b).

## Related, outside this view

- 163 is done on `fix/compaction-developer` and not merged to `main`; `feat/compaction-strategy` holds it (1eaf08ea).

## Order (from Claude)

A1 and A3 first: the current elision silently costs every long gpt-6.2-astra session its recent reasoning. Then A2, which skews the meter and the stop checks. Then 165, so the fixes read one profile instead of model checks scattered over the code. 164's pilot only measures, so it can run beside track A; its hybrid strategies come after A1, since whole-item deletes are A1's fix.
