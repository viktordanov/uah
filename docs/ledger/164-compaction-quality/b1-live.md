# B1 live A/B: elision's shape on gpt-6.2-astra

Date: 2026-12-02. Bug B1 ([BUGS-VIEW.md](../BUGS-VIEW.md)): elision rewrites old tool outputs in place, and on gpt-6.2-astra the server then removes the later reasoning items. The pilot (commit 1eaf95b0, `pilot-report.md` on `ledger/164-compaction-quality`) showed that replays cannot decide it, because the server also removes reasoning when a replayed request differs from the original. So this test uses live sessions.

**Verdict: the default stays `stub`; `auto` does not become the default.** The delete shape fails the first part of the rule: it did not remove fewer reasoning items. The cause is that every delete pass also deleted part of at least one response, and a changed response makes the server drop every later reasoning item, as a stub does. Confidence: high that delete as built does not fix B1 (the first delete pass of every run partly deleted a response, and the counts match). Low on any quality difference between the shapes: both arms passed every run.

## Method

- **Switch:** `UAH_ELIDE_SHAPE` (`stub`, `delete`, `auto`), added in 1eafe0e6. The runs used uah built from that commit.
- **Harness:** `tools/agentbench`, uah only, `-model gpt-6.2-astra -effort high -mode auto -parallel 1`, one process per arm at the same time, each with its own scratch directory and results file.
- **Arms:** `-variant stub -uah-env UAH_ELIDE_SHAPE=stub` and `-variant delete -uah-env UAH_ELIDE_SHAPE=delete`. Both arms had `-uah-config 'model_auto_compact_token_limit = 50000'`, so elision starts early. Everything else is uah's default: elision after 10 calls (2,000-token outputs after 3), remote compaction on.
- **Tasks:** `chat-go-bookmarks` (6 messages), `chat-go-jobqueue` (7), `go-large-repo-guide` (7), 3 repeats per arm: 18 runs.
- **Limit:** a first try at 40,000 tokens was stopped after one run per arm. The context starts at about 15,000 tokens, so elision could not bring it under three quarters of the limit (30,000), and remote compaction ran in its place. At 50,000, every run elided at least once.
- **Measures per run:** the check, user turns, model requests, the tokens, the wall time, and the `compacted` events of `stream.jsonl` by `stats.strategy` (elide, remote, local). Removed reasoning comes from uah's log line "the provider changed the request's input" (`kind=turn`, `removed`, `changes`). The `input_transformed` event comes once per reason in a run, so it cannot give totals. The server reports the same removed items again on each later request, so the sum grows with the number of requests. The table also shows the count per turn request and the share of turn requests with a removal.
- **Tokens for the 20% rule:** input plus output, with the uncached input next to it.

## Results

All runs: median (lowest–highest), 9 runs per arm.

| measure | stub | delete |
| --- | --- | --- |
| runs passed | 9 of 9 | 9 of 9 |
| user turns | 7 (6–7) | 7 (6–7) |
| model requests | 47 (28–57) | 43 (34–56) |
| input tokens | 1,654,146 (1,050,135–2,250,098) | 1,648,932 (1,205,765–2,214,557) |
| cached input | 1,469,056 (982,016–2,065,536) | 1,480,960 (1,141,120–2,053,120) |
| uncached input | 130,695 (64,230–260,365) | 157,617 (64,120–203,974) |
| output tokens | 15,386 (8,299–17,747) | 15,178 (8,144–16,579) |
| input + output | 1,671,047 (1,058,683–2,265,484) | 1,664,110 (1,213,909–2,231,136) |
| wall time (s) | 547 (280–635) | 469 (296–585) |
| elisions | 2 (1–5) | 4 (1–5) |
| remote summaries | 1 (0–2) | 1 (0–1) |
| reasoning items removed (sum over turn requests) | 45 (11–173) | 52 (10–354) |
| removed per turn request | 1.29 (0.26–3.04) | 1.30 (0.23–6.32) |
| turn requests with a removal (%) | 47 (26–67) | 41 (23–78) |

Totals over the 9 runs of each arm:

| total | stub | delete | delete against stub |
| --- | --- | --- | --- |
| reasoning items removed | 676 | 945 | +40% |
| input + output tokens | 15,388,083 | 14,801,359 | −3.8% |
| uncached input tokens | 1,286,388 | 1,210,304 | −5.9% |
| output tokens | 124,991 | 119,311 | −4.5% |
| wall time (s) | 4,352 | 4,008 | −7.9% |
| elisions | 21 | 27 | |
| remote summaries | 9 | 7 | |

Every removal had the reason `prefix_mismatch`. No `model_mismatch` appeared, no local summary ran, and no run stopped automatic compaction.

Per task, the median (lowest–highest):

| task | measure | stub | delete |
| --- | --- | --- | --- |
| chat-go-bookmarks | passed | 3 of 3 | 3 of 3 |
| | input + output | 1,291,599 (1,058,683–1,307,985) | 1,242,140 (1,213,909–1,278,991) |
| | elisions | 1 (1–1) | 1 (1–1) |
| | reasoning removed | 36 (24–45) | 27 (27–52) |
| | removed per turn request | 1.03 (0.86–1.29) | 0.79 (0.77–1.53) |
| chat-go-jobqueue | passed | 3 of 3 | 3 of 3 |
| | input + output | 2,106,377 (1,997,550–2,265,484) | 1,993,242 (1,841,898–2,231,136) |
| | elisions | 3 (2–4) | 4 (3–5) |
| | reasoning removed | 160 (99–173) | 287 (96–354) |
| | removed per turn request | 3.02 (1.87–3.04) | 5.74 (1.96–6.32) |
| go-large-repo-guide | passed | 3 of 3 | 3 of 3 |
| | input + output | 1,671,047 (1,614,889–2,074,469) | 1,664,110 (1,623,685–1,712,248) |
| | elisions | 3 (1–5) | 4 (4–4) |
| | reasoning removed | 40 (11–88) | 36 (10–56) |
| | removed per turn request | 0.85 (0.26–1.60) | 0.82 (0.23–1.30) |

## Why delete removes reasoning too

The session files show the cause. An elision pass picks old calls one by one, so it often hides some calls of a response and keeps the others: for example, a response of a message and five calls loses its last two calls. In all 9 delete runs, the first elision pass already deleted part of 1 to 6 responses, and the later passes added more. A partly deleted response no longer matches what the server made, so the server removes every reasoning item after it (`prefix_mismatch`). That is the same loss as a stub. E1 deleted only whole responses, which is the case that keeps the reasoning; the [compaction README](../../../internal/compaction/README.md) notes that E1 did not check a response that keeps some of its calls. Delete also elided more often (27 passes against 21), and each new pass changes the prefix again. That explains the higher count on chat-go-jobqueue.

Gpt-6.2-astra sends few reasoning items in these runs: 4 to 16 in a session, most responses have none. That is why the counts are low in both arms.

## The rule

Delete becomes the default on gpt-6.2 (shape `auto`) if it removes far fewer reasoning items, solves at least as many tasks, and costs no more than 20% extra tokens.

- **Far fewer reasoning items removed:** no. 945 against 676 in total, a median of 52 against 45 per run, and 1.30 against 1.29 per turn request.
- **At least as many tasks solved:** yes, 9 of 9 in both arms. All checks passed, so they do not separate the arms.
- **At most 20% more tokens:** yes. Delete used 3.8% fewer input and output tokens.

The first condition fails, so the default stays `stub`.

**Next step for B1:** a shape that never changes part of a response. For example, hide a response's calls only when the rules pick all of them, delete them together with the response's reasoning, and leave the other responses unchanged. Test it with this setup, as a third value of `UAH_ELIDE_SHAPE`.

## What limits the result

- **Three runs per task and arm.** That is enough to see that delete is not far better. It is not enough to show a small difference in either direction, or any difference in task success, since all runs passed.
- **The 50,000-token limit is artificial.** Real sessions compact at about 245,000 tokens and elide less often. The mechanism does not depend on the limit.
- **Remote compaction is mixed in.** A remote summary replaces the history, which ends the earlier removals, in both arms (stub 9, delete 7).
- **B5 applies to both arms.** With a fresh state directory, uah does not know gpt-6.2-astra and sends no effort updates. That is the same in both arms.
- **The log is at its default level, warn.** Removals with a routine reason (`turn_boundary`) are logged only at info, so they are not counted. None is expected on gpt-6.2, which keeps earlier reasoning.
- **Runs used:** 18 counted, plus 2 smoke runs at 50,000 (one chat-go-bookmarks run per arm, which showed the same thing: stub 39 removed, delete 42) and 2 completed runs at 40,000, about 25 minutes of extra model time. The 18 runs took 72 minutes, with both arms at the same time.

## B6

No task pastes an image, and no run had a `ViewImage` call, so B6 was not exercised.
