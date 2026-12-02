# View of the ledger: compaction

Started 2026-12-02, last updated 2026-12-02. A view, not a second ledger: intent and progress stay in `LEDGER.md`, the bugs' text in `BUGS-VIEW.md`.

Marks: `[done]` finished · `[run]` an agent is working now · `[wait]` waits for the owner · `[next]` can start · `[later]` depends on something unfinished.

```
COMPACTION-VIEW
│
├── 1. Fix what's broken ─────────────── Bugs list · merged into feat/compaction-strategy
│   ├── B1  closed: on gpt-6.2 any earlier change drops reasoning; no harm seen [done]
│   ├── B2  input_transformations read; warns only on prefix_mismatch          [done]
│   ├── B3  reasoning counted from reported tokens (1.42 → 0.90 on gpt-6.2)    [done]
│   ├── B4  tool definitions counted; evaluation estimates as the engine       [done]
│   ├── B5  bundled model list lacks gpt-6.2-astra                            [next]
│   └── B6  pasted-image calls renamed by compaction (to verify)              [next]
│
├── 2. One place for model differences ─ 165 · ledger/165-model-profile
│   ├── 165 profile table + readers                                           [done]
│   └── compaction's model facts read from it (1eaf8589)                      [done]
│
├── 3. Prove which compaction is best ── 164 · ledger/164-compaction-quality
│   ├── harness: Strategy seam, chained replay, E0, E1                        [done]
│   ├── test tree: prompts, ground truth, expectations (approved)             [done]
│   ├── probe runner, references, judge (V1: 13 of 13 cuts)                   [done]
│   ├── pilot: 258 calls, report in the folder                                [done]
│   ├── fix four probe measures; B1 needs a live test                         [wait]
│   ├── full run: strategies × 3 sessions × rounds 1, 3, 6                    [later]
│   └── hybrid strategies: delete-mask, pinned user words, no re-summary      [later]
│
└── done
    └── 163 compaction loop fix: fix/compaction-developer, not on main        [done]
```

## 1. Fix what's broken

| # | Bug | Mark | Waits for |
|---|---|---|---|
| B1 | Elision drops gpt-6.2's later reasoning | `[done]` | Closed as model behavior: 9/9 tasks passed either way (`164-compaction-quality/b1-live.md`) |
| B2 to B4 | `input_transformations`, reasoning and tool estimates | `[done]` | Nothing: on `feat/compaction-strategy` |
| B5 | The bundled model list lacks gpt-6.2-astra | `[next]` | Agent |
| B6 | Pasted-image calls are named by request position | `[next]` | Agent: verify first |

## 2. One place for model differences

| # | Item | Mark | Waits for |
|---|---|---|---|
| 165 | One model profile in the harness ([folder](165-model-profile/README.md)) | `[wait]` | Owner: review the profile table, `internal/models/profiles.go` |

## 3. Prove which compaction is best

| # | Item | Mark | Waits for |
|---|---|---|---|
| 164 | Compaction quality after many rounds ([folder](164-compaction-quality/README.md)) | `[wait]` | Owner: the B1 live test and the full run |

Read: [compaction strategies](../design/compaction-strategies.md) ("Measures and decision rules", "Results").

## Order (from Claude)

Groups 1 and 2 run side by side; 2 takes over the model checks 1 adds. Group 3 prepares meanwhile; its pilot waits for group 1 (owner, 2026-12-02) and decides B1's default shape. Nothing ships until the owner says.
