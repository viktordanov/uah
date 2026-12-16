# View of the ledger: compaction

Started 2026-12-02, last updated 2026-12-16. [Ledger](LEDGER.md) holds intent and progress. [Bugs](BUGS-VIEW.md) holds the bug reports.

Marks: `[done]` finished · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start · `[later]` depends on something unfinished.

```
COMPACTION-VIEW
│
├── 1. Fix what's broken ─────────────── Bugs list · merged into feat/compaction-strategy
│   ├── B1  closed: on gpt-6.2 any earlier change drops reasoning; no harm seen [done]
│   ├── B2  input_transformations read; warns only on prefix_mismatch          [done]
│   ├── B3  reasoning counted from reported tokens (1.42 → 0.90 on gpt-6.2)    [done]
│   ├── B4  tool definitions counted; evaluation estimates as the engine       [done]
│   ├── B5  bundled model list now has the gpt-6.2 models (1eaf309a)          [done]
│   └── B6  pasted-image calls keep their IDs across compaction (1eaf2020)    [done]
│
├── 2. One place for model differences ─ 165 · released in v1.19.0
│   ├── 165 profile table + readers                                           [done]
│   └── compaction's model facts read from it (1eaf8589)                      [done]
│
├── 3. Prove which compaction is best ── 164 · closed 2026-12-04, released in v1.19.0
│   ├── harness: Strategy seam, chained replay, E0, E1                        [done]
│   ├── test tree: prompts, ground truth, expectations (approved)             [done]
│   ├── probe runner, references, judge (V1: 13 of 13 cuts)                   [done]
│   ├── pilot: 258 calls, report in the folder                                [done]
│   ├── full run: 773 calls; today's uah best at rounds 3+                    [done]
│   ├── S4 hybrid: bigger and worse live                                     [done]
│   ├── S1c (today's uah + 4k ledger): best, +0.9k tokens                     [done]
│   ├── E6: real tasks, 12/12 either way, cost equal                          [done]
│   └── 8k ledger is the default, released in v1.19.0 (1eaf8461)              [done]
│
├── 4. Prepare compaction in the background ── 186                             [wait]
│
└── done
    └── 163 compaction loop fix: released in v1.18.1                          [done]
```

## 1. Fix what's broken

| # | Bug | Mark | Waits for |
|---|---|---|---|
| B1 | Elision drops gpt-6.2's later reasoning | `[done]` | Closed as model behavior: 9/9 tasks passed either way (`../design/compaction-quality/b1-live.md`) |
| B2 to B4 | `input_transformations`, reasoning and tool estimates | `[done]` | Nothing: on `feat/compaction-strategy` |
| B5, B6 | Bundled model list; stable pasted-image IDs | `[done]` | Nothing: on `feat/compaction-strategy` |

## 2. One place for model differences

| # | Item | Mark | Waits for |
|---|---|---|---|
| 165 | One model profile in the harness ([design](../design/model-profile.md)) | `[done]` | Closed: released in v1.19.0 |

## 3. Prove which compaction is best

| # | Item | Mark | Waits for |
|---|---|---|---|
| 164 | Compaction quality after many rounds ([results](../design/compaction-quality/README.md)) | `[done]` | Closed 2026-12-04; the 8k ledger shipped in v1.19.0 |

Read: [compaction strategies](../design/compaction-strategies.md) ("Measures and decision rules", "Results").

## New work after 164

| # | Item | Mark | Outcome |
|---|---|---|---|
| 173 | Verified tool outcomes | `[done]` | Local merge 62e52239 keeps late results and resolves failures by job ID |
| 186 | [Background compaction](LEDGER.md#186--background-compaction) | `[wait]` | [Paired checks](192-runtime-integration/results.md#background-compaction) passed, including restart and a compressed request rejection. A ready summary saved 119 ms in the scripted run. Stopping early cost an extra call. Keep preparation opt-in for the [owner trial](192-runtime-integration/handoff.md#try-it). |
| P3 | [Checkpoint resume](../design/state.md#checkpoint-resume) | `[done]` | Merge 51ac15b2 preserves the original log and recovers interrupted forks. Full replay and checkpoint resume sent the same 226 inputs. |

## Order (from Claude)

Groups 1 and 2 run side by side; 2 takes over the model checks 1 adds. Group 3 prepares meanwhile; its pilot waits for group 1 (owner, 2026-12-02) and decides B1's default shape. Nothing ships until the owner says.
