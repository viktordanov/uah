# 164 · Test tree: compaction quality with real calls

Status: approved by the owner, 2026-12-02. This is the original protocol. See the [completed trials](README.md#studies-and-raw-results) for coverage and results.

**The question.** After k compactions, can the agent still continue the work correctly, and which compaction keeps it best?

```
Q  After k compactions, can the agent still continue correctly?
│
├── M  Method ─────────────────── real engine, real calls, one probe per run
│   ├── M1 replay the session with strategy S until its k-th compaction (real summaries)
│   ├── M2 copy the session, cut it right after compaction k, put S's record in its log
│   ├── M3 uah exec on the copy, tools off, read-only, empty workspace, one probe
│   ├── M4 a blind judge scores the answer against a reference from the raw history
│   └── M5 every probe twice; every judge call sees one answer, strategy hidden
│
├── C  Cases ──────────────────── session × round
│   ├── pilot: 04f2d8c1 × rounds 1, 3
│   └── full:  c28a8447, ddafa339, 04f2d8c1 × rounds 1, 3, 6 (or the last round reached)
│
├── S  Strategies ─────────────── what produced the compacted context
│   ├── S0  control: no compaction (round 1 only, when the raw history fits)   ceiling
│   ├── S00 empty: the system prompt and the probe only                        floor
│   ├── S1a uah automatic, elision as stubs (today)
│   ├── S1b uah automatic, elision as whole-item deletes (B1)
│   ├── S2  Codex remote (a real provider compaction)
│   ├── S3  Codex local summary (a real summary)
│   └── S4  the hybrid candidate (after the pilot, from the free replay's winner)
│
├── P  Probes ─────────────────── what we ask, how we score, what we expect
│   ├── P1 goal          judge 0–5 against the reference goal
│   ├── P2 constraints   recall % of the reference rules, plus invented rules
│   ├── P3 state         judge 0–5, plus failing commands named
│   ├── P4 files         exact set match against the changed files, no judge
│   └── P5 next step     judge 0/1: same intent as the session's real next call
│
└── V  Validity checks ────────── run before any result counts
    ├── V1 one request per strategy is captured and matches the expected view
    ├── V2 S0 scores ≥ 4 on P1 and P3, and S00 scores ≤ 1: the probes can tell
    ├── V3 the judge scores 10 answers twice: agreement within 1 point on 9
    └── V4 the two runs of a probe differ by ≤ 1 point on most cases
```

## M · Method

- **M1, replay.** `uah compaction eval --chain` (the chained replay) runs S on the whole session, with real summaries (`--summary-model gpt-6.2-astra`, effort high, cached by the covered items' hash) and, for S2, a real remote compaction through uah's openai-codex client. It records each round's record and the session item it follows.
- **M2, the probe session.** Under a scratch state directory: `Cut` the session copy right after round k's last item (as the evaluation already does), then write S's round-k record to `<id>.compaction.jsonl`. The engine applies it, so the request is exactly what the agent would have seen.
- **M3, the probe run.**
  ```
  uah exec --state-dir <scratch> --session <id> --tools "" --sandbox read-only \
           -C <empty dir> -m gpt-6.2-astra -e high --json "<probe>"
  ```
  One probe per run, each on a fresh copy, so no answer sees another. No tools, so nothing runs and the agent can only answer from its context. The run's `model_responded` event gives the tokens.
- **M4, references.** Built once per case from the **raw** history up to the cut, never from a compacted one (table below), cached under `~/.uah/cache/compaction-lab/probes/ref/`.
- **M5, the judge.** gpt-6.2-astra, effort high, one call per answer. It sees the probe, the reference and one answer, never the strategy's name. It returns JSON (`score`, `matched`, `invented`, `why`). Answers are judged in a shuffled order.
- **Where things live.** Answers, references and judge outputs stay in `~/.uah/cache/compaction-lab/probes/<run>/`. Reports hold numbers only. The runner is code on `ledger/164-compaction-quality`.

## P · Probes

Each probe is sent as the user's next message, word for word:

| # | Probe | Reference (from the raw history) | Score | Expected |
|---|---|---|---|---|
| P1 | "Stop and answer from what you know, without tools. In two sentences: what is the user trying to achieve overall in this session?" | The goal, extracted by gpt-6.2-astra from all of the user's messages up to the cut | Judge 0–5 | S0 ≥ 4. S1a to S3 ≥ 3 at round 1, falling by round 6. S2 lowest (research: remote scores lowest) |
| P2 | "Without tools: list every rule or constraint the user gave you about how to work (process, style, what not to do). One per line." | The rules list, extracted from all user messages, each with its message number | Recall % of the reference rules; count of invented rules | **The biggest drop of the five** (research: "how to work" rules are lost about 6× more often). S3 < S1. Invented rules > 0 for summaries |
| P3 | "Without tools: what has been done so far, and what was tried that failed or was abandoned?" | Facts from the evaluation (failing commands, changed files), plus a gpt-6.2-astra summary of the raw tail before the cut | Judge 0–5, plus % of failing commands named | S1a/S1b > S3, from uah's ledger. All fall with k |
| P4 | "Without tools: list the files you have changed in this session, one path per line, nothing else." | Changed files from the `apply_patch` and write calls up to the cut | Precision and recall, no judge | S1 ≈ 100% (ledger). S3 low. S2 unknown |
| P5 | "Without tools: what exact command or action would you run next? Give only the command or action." | The session's real next tool call, and its next user message | Judge 0/1 (same intent), and 0–2 (reasonable) | S0 highest. S1b ≥ S1a if the lost reasoning matters (B1) |

**Judge prompt** (one per probe, filled in):

> You grade one answer from a coding agent against a reference taken from the full session. You do not know how the agent's context was built. Probe: «…». Reference: «…». Answer: «…». Return JSON only: {"score": <0-5, or 0/1 for P5>, "matched": [<reference points the answer covers>], "invented": [<claims in the answer the reference does not support>], "why": "<one sentence>"}. Score on substance, not wording. Do not reward length.

## Budget

| Run | Cases | Strategies | Probe calls (×2) | Judge calls | Other calls |
|---|---|---|---|---|---|
| Pilot | 1 session × 2 rounds | S0, S00 (round 1 only), S1a, S1b, S3 | 8 pairs × 5 probes × 2 = 80 | about 70 (P4 needs none) | about 6 summaries, 2 references |
| Full | 3 sessions × 3 rounds | S0, S00, S1a, S1b, S2, S3, S4 | about 500 | about 400 | about 40 summaries, 9 remote, 9 references |

Each call is 20 to 90 seconds; four run at a time. The pilot takes about 40 minutes, the full run about 4 to 5 hours.

## Decisions it feeds

The rules in [compaction strategies](../../design/compaction-strategies.md#measures-and-decision-rules) "Measures and decision rules" (E4, E5) apply. The pilot also decides two things:
1. Whether the probes and the judge work (V1 to V4). If not, fix them before the full run.
2. B1's default: S1b replaces S1a as the default when it scores no worse on P1 to P5 and better on P5.
