# View of the ledger: compaction

Started 2026-12-02, last updated 2026-12-02. A view, not a second ledger: intent and progress stay in `LEDGER.md`, the bugs' text in `BUGS-VIEW.md`.

Marks: `[done]` finished · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start · `[later]` depends on something unfinished.

```
COMPACTION-VIEW
│
├── 1. Fix what's broken ─────────────── Bugs list · fix/compaction-bugs
│   ├── B1  elision rewrites outputs in place: gpt-6.2 loses its reasoning     [run]
│   ├── B2  input_transformations never read: B1 was silent                    [run]
│   └── B3  reasoning tokens estimated ~12× too high: meter, stop checks off   [run]
│
├── 2. One place for model differences ─ 165 · ledger/165-model-profile
│   ├── 165 profile table + readers (1eaf2483, 1eafa7fe)                       [done]
│   └── wire B1 and B3's seams to it, after both merge                        [later]
│
├── 3. Prove which compaction is best ── 164 · ledger/164-compaction-quality
│   ├── harness: Strategy seam, chained replay, E0, E1                        [done]
│   ├── test tree: prompts, ground truth, expectations (approved)             [done]
│   ├── probe runner, references, judge                                       [run]
│   ├── pilot: 80 probes, after group 1 and the runner land (approved)        [later]
│   ├── full run: strategies × 3 sessions × rounds 1, 3, 6                    [later]
│   └── hybrid strategies: delete-mask, pinned user words, no re-summary      [later]
│
└── done
    └── 163 compaction loop fix: fix/compaction-developer, not on main        [done]
```

## 1. Fix what's broken

| # | Bug | Mark | Waits for |
|---|---|---|---|
| B1 | Elision rewrites old tool outputs in place | `[run]` | Agent: a delete shape; 164's pilot picks the default |
| B2 | `input_transformations` is never read | `[run]` | Agent |
| B3 | Reasoning tokens estimated about 12× too high on gpt-6.2-astra | `[run]` | Agent |

## 2. One place for model differences

| # | Item | Mark | Waits for |
|---|---|---|---|
| 165 | One model profile in the harness ([folder](165-model-profile/README.md)) | `[later]` | Claude: wire B1 and B3 to it after both merge |

## 3. Prove which compaction is best

| # | Item | Mark | Waits for |
|---|---|---|---|
| 164 | Compaction quality after many rounds ([folder](164-compaction-quality/README.md)) | `[run]` | Agent: the runner; then Claude runs the approved pilot with group 1 merged |

Read: [compaction strategies](../design/compaction-strategies.md) ("Measures and decision rules", "Results").

## Order (from Claude)

Groups 1 and 2 run side by side; 2 takes over the model checks 1 adds. Group 3 prepares meanwhile; its pilot waits for group 1 (owner, 2026-12-02) and decides B1's default shape. Nothing ships until the owner says.
