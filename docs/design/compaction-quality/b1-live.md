# B1 live A/B: elision's shape on gpt-6.2-astra

Date: 2026-12-02. Bug B1 ([comparison](README.md#fixes-behind-the-comparison)): elision rewrites old tool outputs in place, and on gpt-6.2-astra the server then removes the later reasoning items. The pilot (commit 1eaf95b0, `pilot-report.md` on `ledger/164-compaction-quality`) showed that replays cannot decide it, because the server also removes reasoning when a replayed request differs from the original. So this test uses live sessions.

**Verdict: the default stays `stub`; `auto` does not become the default; no elision shape fixes B1 (see [the conclusion](#conclusion)).** The delete shape fails the first part of the rule: it did not remove fewer reasoning items. In live sessions, the first elision pass of either shape made the server remove every reasoning item then in view, except those deleted with their responses (stub 34 of 34, delete 26 of 28). Confidence: high that delete as built does not fix B1 (18 of 18 runs agree). Low on any quality difference between the shapes: both arms passed every run. The totals do not show that delete is worse either: see [the totals](#results).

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
| remote summaries | 9 | 6 | |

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

## The first elision pass

The sums above count the same removed items again on every later request, and a remote summary ends them, so they depend on how many requests and summaries a run had (stub 9 summaries, delete 6). A cleaner measure is the first turn request after each run's first elision pass: the reasoning items the server removed, against the reasoning items then in view (from the session file, before the pass).

| arm | runs | reasoning items in view | removed on the next turn request | not removed |
| --- | --- | --- | --- | --- |
| stub | 9 | 34 | 34 | 0 |
| delete | 9 | 28 | 26 | 2, both deleted with their responses |

In every run, the first hidden call was in the session's first response, the opening read with many calls, and the pass hid only some of that response's calls. So the first pass changed the first response, and the server then removed every later reasoning item (`prefix_mismatch`): in each of the 18 runs, the count on the next request was exactly that number. That fits "a changed response drops every later reasoning item". In the delete arm, every pass deleted part of at least one response (1 to 6 in the first pass).

Two explanations fit these runs equally, and the data cannot separate them:

- A response with only some of its calls deleted no longer matches what the server made. E1 deleted call and output pairs in a small synthetic history, which kept the reasoning; the [compaction README](../../../internal/compaction/README.md) notes that E1 did not check a response that keeps some of its calls.
- Any deletion before a reasoning item mismatches in a live session. E1 sent full requests over HTTP; live runs send incremental requests over the WebSocket transport, which E1 did not check.

Delete also elided more often (27 passes against 21), and each new pass changes the prefix again. That explains part of the higher count on chat-go-jobqueue.

Gpt-6.2-astra sends few reasoning items in these runs: 4 to 16 in a session, most responses have none. That is why the counts are low in both arms.

## The rule

Delete becomes the default on gpt-6.2 (shape `auto`) if it removes far fewer reasoning items, solves at least as many tasks, and costs no more than 20% extra tokens.

- **Far fewer reasoning items removed:** no. The first pass removed 26 of 28 items in view against 34 of 34; the sums are 945 against 676, a median of 52 against 45 per run, and 1.30 against 1.29 per turn request.
- **At least as many tasks solved:** yes, 9 of 9 in both arms. All checks passed, so they do not separate the arms.
- **At most 20% more tokens:** yes. Delete used 3.8% fewer input and output tokens.

The first condition fails, so the default stays `stub`.

**Next step for B1:** the response-atomic shape was then built and smoked; it drops the reasoning too (below).

## Response-atomic delete: smoke

After the A/B, the delete shape was changed to take whole responses only (1eaf9823): a response's calls, outputs, reasoning and messages go together, or the response stays as it was. Smoke on 2026-12-03, one chat-go-bookmarks run per arm, limit 50,000, built from that commit:

| run | elisions | responses changed in part | reasoning removed (sum) | turn requests with a removal | per request |
| --- | --- | --- | --- | --- | --- |
| stub | 1 | – (stubs) | 24 | 8 | 3 |
| delete, WebSocket | 1 | 0 | 40 | 10 | 4 |
| delete, HTTP (`responses_websocket = false`) | 1 | 0 | 36 | 9 | 4 |

All three passed, and every removal was `prefix_mismatch`. Both delete runs deleted only whole responses, yet the server removed every reasoning item after the first deleted response. So the first explanation above does not hold alone: in live sessions, deleting whole items before a reasoning item also drops the later reasoning, over either transport. These runs had no pasted image (B6), and no `configuration_update` item, because B5 keeps uah from sending effort updates. E1 deleted every call of its history, and its only reasoning came in a response after all of them, which may be why it kept it.

The main A/B was not run again for this shape.

## Conclusion

On gpt-6.2-astra, any change before a reasoning item, an edit in place or a deletion, makes the server drop every later reasoning item. So no elision shape fixes B1. Both arms passed 9 of 9 at the same cost, so the loss shows no measurable harm on these tasks. The default stays `stub`; the response-atomic delete shape (1eaf9823) and the `UAH_ELIDE_SHAPE` switch stay for later tests.

**Design consequence:** on such models only appending keeps the reasoning. A strategy should change earlier items rarely and in batches, at compaction boundaries, not a few at a time between them.

## What limits the result

- **Three runs per task and arm.** That is enough to see that delete is not far better. It is not enough to show a small difference in either direction, or any difference in task success, since all runs passed.
- **The 50,000-token limit is artificial.** Real sessions compact at about 245,000 tokens and elide less often. The mechanism does not depend on the limit.
- **Remote compaction is mixed in.** A remote summary replaces the history, which ends the earlier removals, in both arms (stub 9, delete 6). Delete needed fewer summaries; with 3 runs per task, that may be chance.
- **B5 applies to both arms.** With a fresh state directory, uah does not know gpt-6.2-astra and sends no effort updates. That is the same in both arms.
- **The log is at its default level, warn.** Removals with a routine reason (`turn_boundary`) are logged only at info, so they are not counted. None is expected on gpt-6.2, which keeps earlier reasoning.
- **Runs used:** 24 started, over the cap of about 20: the 18 counted; 2 smoke runs at 50,000 (one chat-go-bookmarks run per arm, which showed the same thing: stub 39 removed, delete 42); 2 completed runs at 40,000; and 2 chat-go-jobqueue runs at 40,000 stopped after a few minutes. The extra runs took about 25 minutes of model time. The 18 runs took 72 minutes, with both arms at the same time.

## Every run

Removed is the sum over turn requests; requests are the main agent's (no run spawned subagents).

| arm | task | repeat | passed | requests | input | cached | output | wall (s) | elisions | remote | removed | requests with a removal |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| stub | chat-go-bookmarks | 1 | yes | 35 | 1,299,686 | 1,235,456 | 8,299 | 309 | 1 | 0 | 36 | 9 |
| stub | chat-go-bookmarks | 2 | yes | 28 | 1,050,135 | 982,016 | 8,548 | 280 | 1 | 0 | 24 | 8 |
| stub | chat-go-bookmarks | 3 | yes | 35 | 1,282,977 | 1,215,488 | 8,622 | 305 | 1 | 0 | 45 | 9 |
| stub | chat-go-jobqueue | 1 | yes | 53 | 1,979,803 | 1,857,280 | 17,747 | 635 | 2 | 1 | 99 | 25 |
| stub | chat-go-jobqueue | 2 | yes | 57 | 2,250,098 | 2,065,536 | 15,386 | 542 | 4 | 1 | 173 | 28 |
| stub | chat-go-jobqueue | 3 | yes | 53 | 2,089,267 | 1,935,744 | 17,110 | 588 | 3 | 1 | 160 | 25 |
| stub | go-large-repo-guide | 1 | yes | 55 | 2,057,229 | 1,796,864 | 17,240 | 574 | 5 | 2 | 88 | 37 |
| stub | go-large-repo-guide | 2 | yes | 47 | 1,654,146 | 1,419,264 | 16,901 | 572 | 3 | 2 | 40 | 25 |
| stub | go-large-repo-guide | 3 | yes | 43 | 1,599,751 | 1,469,056 | 15,138 | 547 | 1 | 2 | 11 | 11 |
| delete | chat-go-bookmarks | 1 | yes | 35 | 1,233,784 | 1,169,664 | 8,356 | 296 | 1 | 0 | 27 | 9 |
| delete | chat-go-bookmarks | 2 | yes | 34 | 1,270,120 | 1,195,648 | 8,871 | 319 | 1 | 0 | 52 | 13 |
| delete | chat-go-bookmarks | 3 | yes | 34 | 1,205,765 | 1,141,120 | 8,144 | 299 | 1 | 0 | 27 | 9 |
| delete | chat-go-jobqueue | 1 | yes | 50 | 1,977,265 | 1,819,648 | 15,977 | 585 | 5 | 1 | 287 | 39 |
| delete | chat-go-jobqueue | 2 | yes | 56 | 2,214,557 | 2,053,120 | 16,579 | 569 | 4 | 1 | 354 | 40 |
| delete | chat-go-jobqueue | 3 | yes | 49 | 1,826,242 | 1,679,488 | 15,656 | 521 | 3 | 1 | 96 | 20 |
| delete | go-large-repo-guide | 1 | yes | 43 | 1,607,905 | 1,438,592 | 15,780 | 482 | 4 | 1 | 10 | 10 |
| delete | go-large-repo-guide | 2 | yes | 43 | 1,648,932 | 1,480,960 | 15,178 | 469 | 4 | 1 | 56 | 28 |
| delete | go-large-repo-guide | 3 | yes | 44 | 1,697,478 | 1,493,504 | 14,770 | 468 | 4 | 1 | 36 | 31 |

## B6

No task pastes an image, and no run had a `ViewImage` call, so B6 was not exercised.
