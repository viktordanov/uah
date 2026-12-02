# S4 offline: the chained replay and V1

2026-12-03. S4 is uah's hybrid strategy, `compaction.Hybrid` ([The hybrid strategy](../../../internal/compaction/README.md#the-hybrid-strategy)). This report has numbers only. No model was called.

## How it ran

```
uah compaction eval --chain --cache <empty folder> \
  --strategy "uah automatic (stub)" --strategy "uah automatic (delete)" \
  --strategy "codex (summary)" --strategy "codex remote (item ≈ summary)" \
  --strategy "claude code style" --strategy "uah hybrid" \
  ~/.uah/cache/compaction-lab/sessions
```

- The six approved sessions, with a window of 272,000 and an automatic limit of 244,800.
- Every summary is the stub (104 stubs). A stub's facts count for nothing. So for Codex's summary and S5, the fact columns are lower bounds. For S4 and uah automatic, the facts come from rules (the ledger or the state), so they are real.
- S4's floor leaves out its real summary log. Each entry adds about 2k to 4k tokens, up to the log's cap of 12,000.

## Rate

Compactions per million tokens of raw history, as the median over the sessions.

| strategy | compactions | summary calls | rate |
| --- | --- | --- | --- |
| codex (summary) | 20 | 20 | 3.38 |
| uah automatic (stub) | 30 | 10 | 4.87 |
| uah automatic (delete) | 31 | 9 | 5.36 |
| uah hybrid (S4) | 23 | 23 | 3.51 |
| claude code style (S5) | 22 | 22 | 3.51 |

On c28a8447, the longest session, the counts are: Codex 11, automatic 17, S4 13 and S5 12.

## Per round

Each cell is the median over the sessions that reached round k. k = 1: 6 sessions; k = 2: 4; k = 3: 2 to 4; k = 6: 1 (c28a8447).

| strategy | k | floor | changed files | failing commands | paths read | first user message | re-fetch |
| --- | --- | --- | --- | --- | --- | --- | --- |
| codex (summary) | 1 | 20,754 | 0% | 0% | 7% | 6 of 6 | 28% |
| | 3 | 21,540 | 2% | 0% | 6% | 2 of 2 | 42% |
| | 6 | 27,471 | 29% | 0% | 28% | 1 of 1 | 20% |
| uah automatic (stub) | 1 | 117,261 | 100% | 100% | 100% | 6 of 6 | 10% |
| | 3 | 45,901 | 80% | 84% | 69% | 4 of 4 | 38% |
| | 6 | 109,223 | 94% | 77% | 91% | 1 of 1 | 10% |
| uah automatic (delete) | 1 | 99,085 | 100% | 93% | 67% | 6 of 6 | 10% |
| | 3 | 97,142 | 96% | 100% | 80% | 4 of 4 | 32% |
| | 6 | 44,018 | 73% | 65% | 83% | 1 of 1 | 5% |
| uah hybrid (S4) | 1 | 51,325 | 100% | 100% | 100% | 6 of 6 | 28% |
| | 3 | 55,775 | 100% | 100% | 67% | 3 of 3 | 40% |
| | 6 | 98,768 | 100% | 88% | 90% | 1 of 1 | 20% |
| claude code style (S5) | 1 | 40,064 | 28% | 0% | 23% | 6 of 6 | 28% |
| | 3 | 49,078 | 12% | 0% | 21% | 3 of 3 | 81% |
| | 6 | 55,719 | 45% | 0% | 35% | 1 of 1 | 45% |

On c28a8447, S4 keeps every changed file through round 7, then 97% to 90% by round 10. It keeps every failing command through round 5, then 71% to 89% in rounds 6 to 10. In the same rounds, uah automatic keeps 68% to 94% of the changed files and 56% to 85% of the failing commands.

## S4's floor, by part

The parts of S4's request after compaction, in tokens, with stub summaries, from the same replay as the tables above (c28a8447 rounds 1 to 10, ddafa339 and 04f2d8c1 rounds 1 to 3). The parts add up to each round's floor.

| part | range over the rounds measured |
| --- | --- |
| system message | 7,800 |
| tools | 6,300 to 24,600 (the session's) |
| prepared context | 0 to 700 |
| pinned user messages | 1,100 to 13,400 |
| state (files, attempts, reads, skills named) | 700 to 3,600 |
| skill bodies loaded again | 7,800 to 24,300 |
| last 5 tool calls, verbatim | 1,600 to 46,900 |
| summary log | stubs only |

The last calls are as large as in uah automatic's summary. Of the parts that S4 adds, the skill bodies are the largest. They use S5's caps: 5,000 tokens each and 25,000 in all.

## What this does not show

- **Space against today's uah.** uah automatic's large floors here are elision rounds. Codex's remote shape (the item at the summary's size, with the user messages up to 64,000 tokens) has the same floors offline as Codex's summary: 20,754, 21,540 and 27,471 at rounds 1, 3 and 6. In the pilot, today's uah (elision, then the real remote compaction) sent 13,194 tokens at round 3. S4 is larger than both.
- **Merges.** Stub summaries never fill the log's cap, so no merge ran here; the unit tests cover it. A merge is a second summary call in that compaction. On a long session, the oldest merged stretch grows each round. When its items, with long tool outputs as stubs, no longer fit one call, the merge stops and the log grows past its cap.
- **Pinning (H13).** Every strategy kept 100% of the user messages, because all the user messages of these sessions fit in each cap.

## V1

`uah compaction probe --v1 docs/ledger/164-compaction-quality/full-s4-plan.json`, with the uah built from the branch:

- 7 of 9 probe runs sent the expected request. Each of the 7 sent 1 request, with 0 compactions.
- The other 2 cuts are skipped because of the plan: ddafa339 and 04f2d8c1 reach 3 rounds with S4, and round 3 is already probed.
