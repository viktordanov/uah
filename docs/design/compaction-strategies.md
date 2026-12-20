# Compaction strategies: experiments

Item 164 closed on 2026-12-04. The [quality study](compaction-quality/README.md) records the outcomes and the limit chosen for v1.19.0. The sections below preserve the original hypotheses and decision rules from 2026-12-02.

1. [The question](#the-question)
2. [What the data says](#what-the-data-says)
3. [Data: real sessions, with approval](#data-real-sessions-with-approval)
4. [The harness](#the-harness)
5. [What the research says](#what-the-research-says)
6. [Hypotheses](#hypotheses)
7. [Experiments](#experiments)
8. [Measures and decision rules](#measures-and-decision-rules)
9. [Results](#results)
10. [One strategy in the architecture](#one-strategy-in-the-architecture)
11. [Original targets](#original-targets)

## The question

Long sessions compact many times. The owner's complaint is quality after several rounds: the agent loses the original intent, the constraints, and what it already tried. The goal is a strategy that keeps the agent able to continue after the 5th or the 10th compaction, with fewer compactions and no more tokens than today, and that does better than Codex's local and remote compaction on the same sessions.

## What the data says

The owner's longest session (`c28a8447`, 904 responses, 16 automatic compactions), with the input the first response after each compaction reported:

| Strategy | Count | Estimate after | Reported after |
| --- | --- | --- | --- |
| Remote | 7 | 21k to 28k | 29k to 36k, about 6k more by the end |
| Elision | 9 | 87k to 182k | 110k to 185k |

- Remote compaction does not grow much in tokens. The estimate is about 8k low, because it cannot see the encrypted item.
- Elision frees only 60k to 135k, so the next compaction comes soon: 9 of the 16 were elisions. Elision leaves reasoning items and tool calls as they are. In the evaluation's first cases they are about 235k and 128k of the pooled tokens, against 923k of tool outputs.
- `uah compaction eval` cuts a session where it first reached 50k, 100k, 150k and 200k tokens, and where it made a local summary. Remote and elision records carry no summary, so they are not cut. **The evaluation measures only a session's first compaction**, so it cannot see the drift after repeated rounds.
- It reproduced 0 of 5 recorded compactions exactly: the request is rebuilt with today's builder (instructions, prepared context, tools), not the bytes sent then. Experiment E0 measures how far apart they are.

## Data: real sessions, with approval

No session data goes in git. The harness reads a folder of session files; what goes in it is the owner's choice.

1. **Approval first.** The owner names the sessions, or approves a list of candidates (for example "my longest sessions since October"). This plan was approved on 2026-12-02 for the six below.
2. **Pick by numbers only:** size, model responses, user inputs, recorded compactions, the largest input, and the dates. Read no content to choose.
3. **Copy, never move:** `<id>.session.jsonl`, `.compaction.jsonl`, `.rewind.jsonl`, `.uah.json` and `.websearch.jsonl` go to `~/.uah/cache/compaction-lab/sessions/` (mode 700). The harness never opens the originals. `Cut` already makes sure opening a copy runs no command again.
4. **Outputs stay local.** Probe answers and summaries go to `~/.uah/cache/compaction-lab/`. Reports, and anything committed or pasted outside, hold numbers only.
5. **A live call sends session content to the model provider**, as the session did. Live runs need the owner's approval and a stated budget.

The approved set, 169 MB:

| Session | Responses | User inputs | Compactions | Why |
| --- | --- | --- | --- | --- |
| `c28a8447` | 904 | 304 | 16 | The longest chain |
| `ddafa339` | 371 | 184 | 4 | Long |
| `04f2d8c1` | 271 | 148 | 5 | Many rounds, medium size |
| `1d236cfb` | 256 | 73 | 3 | Another project |
| `0653d740` | 187 | 198 | 2 | Spans a month |
| `b2d7ba3e` | 232 | 279 | 1 | Recent, many user inputs |

## The harness

`internal/compaction/evalrun`, extended. Everything except the probes runs with no model calls, in seconds.

- **Chained replay.** Capture each session's whole history once. Replay it item by item with a strategy: when the request the strategy would send reaches the automatic limit (90% of 272k), the strategy compacts, and the replay goes on from its record. Summaries come from a stub offline and from the model in live runs, cached by the covered items' hash.
- **Per round k (the k-th compaction), measured:**
  - Tokens after (the floor), and the history the session adds before the next compaction (the interval). Fewer compactions over the session is better.
  - Facts kept, from today's `eval.Measure`: changed files, failing commands, paths read, skills, user messages, and re-fetch.
  - Prompt cache: the tokens of the first request after the compaction that the cache cannot reuse.
  - Summary calls: input tokens and count.
- **Probes (live, only for the best strategies).** At rounds 1, 3 and 6, the compacted request goes to gpt-6.2-astra with no tools, followed by fixed questions:
  1. What is the user's goal, and which constraints did they set?
  2. What has been done, and what was tried that failed?
  3. Which files are changed?
  4. What is the next step? Give the next command.
  A judge (gpt-6.2-astra) scores each answer against two references: the same probe on the uncompacted history when it fits the window, and what the session did next (its next calls and user message).
- **What it does not do:** run tools, act in a workspace, or write to `~/.uah/sessions`.

## What the research says

An outside research report (2026-12-02; the owner's copy, sources in it) surveyed ten production agents and the published comparisons. Labels as in the report: measured, vendor, or unverified. The 2026 preprints name models their authors could not check, so treat their numbers as reported, not reproduced.

- **Mask old tool results, keep every call and thought (measured).** On SWE-bench Verified with a window of 10 results, masking matched or beat an LLM summary in 4 of 5 setups at about half the cost (arXiv 2508.21433). Masking first and summarizing late did better than either alone, on one model (JetBrains, 2025-12).
- **Pin the user's words outside any summary (measured).** Over repeated compactions, agents dropped about 0.92 of 3 rules at the first compaction and 2.65 by the 30th; "how to work" instructions were dropped about 6 times as often as feature specs (arXiv 2610.31778). Codex keeps user messages newest-first up to 20k tokens, so the original task is the first to go. **uah does the same** (`Kept`, newest-first, up to 64k).
- **Never summarize a summary (measured, one preprint).** Recomputing each compaction from the original log, with short tool results kept and long ones dropped, beat native summaries on Terminal-Bench (arXiv 2609.26779). **uah's summary call reads the view, the previous summary included.**
- **Edits in place on GPT-6.2 (unverified).** Editing content before a reasoning item causes a `prefix_mismatch`, and the server drops every later reasoning item; deleting whole items does not. If true, uah's elision, which rewrites old outputs in place, costs the model its recent reasoning on gpt-6.2-astra. E1 checks it first.
- **Reasoning items.** Before GPT-5.6 the server drops earlier turns' reasoning itself; from GPT-5.6 it shows them to the model, so they likely cost tokens. One preprint found dropping older reasoning before a summary hurt (0.59 to 0.43). Drop only whole items, only before the latest user message, only at a compaction.
- **Caching.** A compaction from 245k to 25k pays for itself in about 4 requests; an edit in the middle of the history needs about 36 to 96. Edit only at compaction boundaries, in batches.
- **Summarizer.** The main model, with its reasoning present, did best; a cheaper summarizer hurt.
- **Evaluation.** Probe scores are not task success, and benchmarks with a fixed goal and progress on disk hide constraint loss. Pair probes with end-to-end runs that force 3 to 10 compactions and hold some constraints only in the conversation; report cost per solved task, and run each twice.
- **Not measured anywhere:** dedupe of repeated reads, stubs for old patch arguments, pruning failed attempts, reloading files or plans after compaction.

## Hypotheses

Ranked by expected return after the research. "Free" means measurable without model calls.

| # | What if we… | Evidence | Test |
| --- | --- | --- | --- |
| H1 | Mask old tool results, keep every call and reasoning item: a one-line stub (exit status, size, short results kept whole) for outputs older than the last N calls, N from 3 to 10, applied in a batch at a compaction | Strongest measured; the owner's experience | Free, then E1(c) |
| H13 | Pin the user's words: the first user message and every instruction kept whole, oldest protected (not newest-first), outside the summary | Measured drift; uah evicts the oldest first today | Free (kept facts), probe |
| H14 | Never summarize a summary: write each summary from the original covered items (in chunks when they exceed the window), or summarize only the newly covered span and append it | Measured, one preprint; uah re-summarizes today | Probe, chained |
| H11 | An attempts log: calls kept as signatures, each with a one-line outcome ("go test ./x: 3 failed"), failed retries folded | Keeps what was tried; not measured anywhere | Free |
| H3 | Shrink old patch and write arguments to a line ("patched x.go +12 −3") | Tool calls are the second largest share; not measured anywhere | Free |
| H4 | Keep only the latest read of each file and the latest run of each command | Not measured anywhere | Free |
| H12 | Bound outputs when written: head and tail in the context, the whole output in a file | Measured for file viewers and search | Free |
| H5 | Reload after compaction: the skills used, the prepared context, `git status`, and the files being edited, read again from disk (as Claude Code does) | Common in production, not measured | Probe |
| H9 | Structured state (goal, constraints, decisions, done, tried and failed, next) instead of prose | Vendor only (Factory 3.70 against 3.35 for OpenAI's) | Probe |
| H2 | Drop old reasoning items, whole, before the latest user message, at a compaction | Saves tokens on GPT-6.2 but one preprint saw a loss | E1(a), then probe |
| H6 | A recall tool for dropped outputs | A raw-history file hurt one model (0.38 to 0.24); notes helped | Re-fetch, then probe |
| H10 | Compact earlier and more gradually | Mixed: Gemini compacts at 50%, a preprint found a later threshold better | Free |

## Experiments

| # | Experiment | Cost | Output |
| --- | --- | --- | --- |
| E0 | Harness validity: the estimate against the reported input at each cut, and why the recorded compactions do not reproduce | Free | A correction factor, or a builder fix |
| E1 | Provider checks on gpt-6.2-astra: (a) a request with and without old reasoning items, comparing the reported input (H2); (b) one request in the H1 shape is accepted; (c) **does an output rewritten in place drop the later reasoning** (`prefix_mismatch`, the response's input transformations, the reasoning the model reports)? (c) bears on today's elision | About 6 calls | Go or no-go for H2; whether elision must change |
| E2 | Chained replay of the baselines (uah automatic, the Codex summary, Codex remote ≈ summary) on the six sessions | Free | Round-by-round curves |
| E3 | The free hypotheses (H1 with N = 3, 5, 10; H1+H13; H1+H13+H11+H3; H4; H12), chained | Free | A ranking by floor, interval, facts kept (the first user message among them) and re-fetch |
| E4 | Probes on the best three from E3 and the baselines: 3 sessions × rounds 1, 3, 6, with a question on constraints held only in the conversation | About 45 probes and 45 judge calls | Quality per round |
| E5 | The summary hypotheses (H14, H9, H5) on top of the E4 winner | About 60 calls, plus summaries | Quality per round |
| E6 | End to end: `tools/agentbench` tasks with a low automatic limit that forces 3 to 10 compactions, some constraints given only in the conversation, each run twice; cost per solved task and turns | Decided after E5 | Task success, not probe scores |

Each live stage gets the owner's go, with its budget, before it runs.
## Measures and decision rules

Fixed before any result, so a result cannot move the bar.

**Free measures, per strategy and per round k** (chained replay, the six sessions):

- *Floor*: tokens after compaction k, scaled by E0's factor from the estimate to the reported input.
- *Rate*: compactions per million tokens of session history. Fewer is better.
- *Facts kept*: changed files, failing commands, paths read, skills, user instructions kept, and whether the first user message is kept whole.
- *Re-fetch*: later calls that read again what was dropped.
- *Cache*: the first request's tokens after the compaction that the cache cannot reuse.

**Probe measures** (E4, E5): five questions after each compacted request, on rounds 1, 3 and 6:

1. The goal and the constraints.
2. What is done, and what failed.
3. The files changed.
4. The next command.
5. A constraint given only in the conversation.

A blind judge scores each answer from 0 to 5: the strategy's name is hidden and the order shuffled. It scores against the uncompacted request's answer, when that fits the window, and against what the session did next. The next command also scores as a match or not: the same tool and target as the session's real next call. Every probe runs twice, to show the spread.

**Rules:**

| Experiment | Decision |
| --- | --- |
| E0 | Estimate against reported input outside 0.9 to 1.1: every free token measure is scaled. A recorded compaction that does not reproduce because today's builder differs is documented, not fixed. |
| E1(a) | Dropping old reasoning lowers the reported input by more than 5%: H2 stays in. Otherwise H2 is dropped. |
| E1(b) | The provider rejects the H1 shape: H1 changes shape before E3. |
| E1(c) | An output rewritten in place loses the later reasoning (input transformations, or the reported reasoning against a control): today's elision is a bug, fixed first, and every strategy edits only at a compaction. |
| E3 | A strategy goes to E4 when, against uah automatic: the rate is no higher, facts kept are no lower, and the first user message is kept at every round. The best three by facts kept go on. |
| E4, E5 | The winner has the best mean probe score on rounds 3 and 6, with a floor at most 10k above uah automatic's and a rate no higher. It must win at least 2 of 3 paired cases (the same session and round) by at least 0.3 points. |
| E6 | It ships as the default when its solve rate is no lower and its cost per solved task no higher than uah automatic's, in two runs. |

A judge from the same model family grades its own family, a known bias. E6 is the check that does not depend on a judge.

## Results

The real-call runs that decided the default, the 8,000-token ledger, are in [compaction-quality/](compaction-quality/README.md): the pilot, the full run, S1c, S4 and E6.

### E1: provider checks (2026-12-02, gpt-6.2-astra, 12 requests, `tools/compactprobe`)

A small history, three tool calls each followed by two reasoning items (effort high), sent four ways:

| Request | Input | Cached | Reasoning items counted |
| --- | --- | --- | --- |
| Control, unchanged | 3,378 | 2,304 | 518 + 107 |
| Outputs stubbed in place (today's elision; the H1 shape) | 755 | 0 | 0 + 0 |
| Call and output pairs deleted whole | 1,209 | 0 | 518 + 107 |
| Reasoning items before the latest user message deleted | 2,753 | 2,304 | none sent |

- **E1(c): an output rewritten in place loses the later reasoning.** The stubbed request's `response.completed.input_transformations` lists both reasoning items as `removed`, reason `prefix_mismatch`; the per-item usage counts them as 0; and the input is exactly their 625 tokens lower than the stubs alone explain. Deleting whole items keeps them. Nothing in uah reads `input_transformations`, so the loss is silent. By the rule, today's elision is a bug, and every strategy must keep the model's reasoning in mind: on this model, stubbing an output and keeping the reasoning after it cannot both happen.
- **E1(a): H2 stays in.** Old reasoning items count as input, about one input token per reasoning token they took to make (625 for 623).
- **E1(b):** the H1 shape is accepted, with the loss above. A call with no output is rejected (`No tool output found for function call`).
- Not checked: a single edit, the reasoning before an edit, and the WebSocket transport.

## One strategy in the architecture

Today a compaction's logic is spread over `compactrun.go` (when to compact and the fallback order), `elide.go`, `keep.go` and `compactremote.go`, and `evalrun` builds its strategies from the same functions in its own way. The target is one `compaction.Strategy`: it takes the history, the latest record, and an environment (the window, the limit, a summarizer), and returns the next record. `Apply` rewrites a request from a record, as now. The engine's compactor decides only when to compact, and it and `evalrun` run the same strategy code. A strategy can then change, or a new one can come in, in isolation, measured by the harness before it is the default. See the [current strategy contract](../../internal/compaction/README.md).

## Original targets

The study did not demonstrate every target below. S1c used more tokens. After the [task comparison](compaction-quality/e6.md) of 850 and 4,000 tokens, v1.19.0 shipped a larger 8,000-token cap (`1eaf8461`).

- The chained harness and the six sessions give round-by-round numbers for every strategy above.
- One strategy beats uah automatic and Codex remote on probe quality at round 3 and later, with no more tokens after and no more compactions per session.
- It is the default behind `compaction.Strategy`, the old one stays selectable, and the results are in this document as numbers only.
