# Does a shared task list help three UAH workers?

## Summary

**Give known work an owner up front.** On changing work, the shared queue cut median time to a correct submission from 40.2 to 31.8 seconds. It also supplied an input the parent otherwise had to forward. When both teams got that input automatically, the team with preset assignments finished about two seconds sooner in both comparisons. Fixed work slowed with the queue. No team duplicated a check.

## What must be done

**Owner review pending.** Keep parent-led delegation and test visible reporting of unfinished workers first. Measure a simple ownership rule and timely delivery of missing inputs on real coding tasks before considering a queue. Revisit claims for work that cannot be assigned ahead of time. These small, explicitly delegated trials leave solo performance and automatic selection open.

## What changed across 24 live teams

All [24 teams](pilot.csv) passed. Their 120 checks each ran once. All 72 children finished before successful submission. All 389 provider requests succeeded on their first attempt. The brief explicitly required waiting, so these runs cannot estimate how often a parent normally exits early (`pilot.csv:2–25`).

Each row covers four runs. Times are medians in seconds to first correct submission and exit. Requests and tokens sum the parent and all workers. The proxy uses the benchmark’s placeholder rates of $1.25, $0.125 and $10 per million uncached input, cached input and output tokens, divided by passes. Actual plan charges are unknown (`tools/agentbench/README.md:355–360`, `tools/agentbench/bench/timeline.go:187–197`).

| Work and arm | Verified (range) | Exit | Requests | Uncached input | Cached input | Output | Proxy per pass |
|---|---:|---:|---:|---:|---:|---:|---:|
| Fixed, parent | 21.0 (19.3–22.0) | 22.6 | 43 | 51,229 | 221,521 | 3,119 | 0.03073 |
| Fixed, peer | 22.0 (21.5–22.7) | 23.6 | 47 | 34,778 | 265,418 | 3,290 | 0.02739 |
| Fixed, claim | 23.7 (22.4–25.0) | 25.4 | 56 | 35,654 | 319,449 | 3,577 | 0.03007 |
| Changing, parent | 40.2 (39.1–41.3) | 41.8 | 82 | 56,721 | 483,305 | 5,730 | 0.04715 |
| Changing, peer | 41.5 (34.6–42.7) | 43.0 | 83 | 38,216 | 500,186 | 5,150 | 0.04045 |
| Changing, claim | 31.8 (31.0–34.2) | 33.4 | 78 | 48,264 | 448,888 | 4,456 | 0.04025 |

**On fixed work, all twelve polls found an empty queue.** Each claim worker was told to check before returning. Claims took 1.0–3.7 seconds longer in every matched run. No fixed team had a peer message to send. Those runs expose ordinary variation between identical parent and peer tasks.

**Claims met the [pilot threshold](research.md#three-worker-trial) on changing work.** They saved 5.9–10.3 seconds across four pairs and lowered the cost proxy. Median time to verification fell 20.8%. Workers spent less time idle while checks waited. Claims bundled automatic task posting, input delivery and execution. This comparison cannot identify the benefit of SQL or of self-assignment alone.

Two workers discovered the same check, `overlap`. Another check, `slot`, needed an input from pricing. The table gives median times in seconds and counts `send_input` across all four runs.

| Changing work | Parent sends, total | Delay to start slot | Delay to start overlap | Idle with ready work | Last check finished | Last excluding slot |
|---|---:|---:|---:|---:|---:|---:|
| Parent | 8 | 11.82 | 18.52 | 11.17 | 32.73 | 32.73 |
| Peer | 4 | 4.13 | 22.76 | 14.53 | 36.64 | 36.64 |
| Claim | 0 | 1.82 | 4.83 | 0 | 22.85 | 19.94 |

All four peer messages reached schedule. The delay to start `slot` fell, but assigning `overlap` still held up the result. Peer teams beat the parent once in four pairs. Workers took all 16 available claims and made 12 empty polls. Excluding `slot` from the last completion still leaves a gap. This calculation holds the observed schedule fixed (`pilot.csv:5–10,17–19,23–25`).

**Cache variation matters.** Eight of 72 workers had no cached input on their first response, including all three in the last parent run. Before that last block the changing claim runs had 39,006 uncached input tokens against the parent’s 29,947. The full sample reverses that order. Run order, provider load and cache warmth can affect the comparison (`pilot.csv:8,14,19,22,25`).

## Could a fixed owner do as well?

After the main pilot, [two exploratory pairs](pilot-rules.csv) gave both approaches the same automatic input for `slot`. One helper assigned `tax` and `overlap` to pricing, `stock` to inventory and `slot` to schedule. The other used the same claim loop as before. The [patch](pilot-rules.patch.txt) used fresh seeds, reversed the order in pair 6 and allowed only one provider attempt (`pilot-rules.patch.txt:17–29,32–68`). Keep these results separate from the original 24.

| Pair and arm | Last check | Verified | Exit | Requests | Uncached input | Cached input | Output | Empty polls |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 5, fixed owner | 25.02 | 29.95 | 31.41 | 15 | 8,950 | 86,758 | 1,021 | 0 |
| 5, claim | 22.12 | 32.01 | 33.40 | 19 | 9,278 | 111,942 | 1,117 | 3 |
| 6, claim | 22.35 | 31.55 | 32.98 | 19 | 9,259 | 111,882 | 1,090 | 3 |
| 6, fixed owner | 23.04 | 28.96 | 30.56 | 15 | 3,398 | 92,528 | 1,031 | 0 |

All four teams passed with three workers apiece and no repeated checks or retries. With fixed ownership, pricing ran its two checks concurrently in both pairs. With claims, pricing took `stock` and inventory took `overlap`. Inventory took `slot` in pair 5 and schedule took it in pair 6. Claims finished the checks sooner in both pairs. The time to collect and submit results erased that gain. Three empty polls contributed work, but these timings cannot isolate their effect (`pilot-rules.csv:2–5`).

The last fixed-owner parent reused 5,632 tokens on its first request, the only parent in 28 to do so. This helps explain its low uncached input. That detail comes from checking the synthetic parent journals separately. The CSV's first-request columns cover workers only. Both approaches used experimental helpers. Two pairs leave open whether the same rule helps with less predictable discoveries.

## Controls and checks

On 2026-12-21 the installed `uah v1.24.3` with `uah-core v0.16.0` ran live `gpt-6.3-astra` on `openai-codex` at medium effort and standard service. The binary supplied no exact revision. Only documentation and a comment differ under `cmd/`, `internal/` and `go.mod` between `viktordanov/uah` release `v1.24.3` (`1eafe3d1`) and study base `1eaf5581`.

The [runner](pilot-run.py.txt) isolated each team’s workspace, home, state and config, disabled skills, instructions and context preparation, and used `workspace-write --ask never` with a 110-second cap. Teams ran serially. Seed 202 randomized workload order and each workload’s initial arm order. The first three blocks rotated the arms, then the fourth randomized again (`pilot-run.py.txt:5–60,68–82`).

Every parent was told to launch three fresh workers concurrently, keep ownership clear, wait and submit all results. The [fixture](pilot-lab.py.txt) replaced the planned Go suites with short pseudocode diagnoses and timed checks. Pricing, inventory and schedule each took three seconds on fixed work. On changing work they took one, four and eight seconds respectively, then revealed four two-second checks. Pricing found `tax`, inventory found `stock`, both found `overlap` and schedule needed pricing’s input for `slot`.

| Arm | How the changing checks reached a worker |
|---|---|
| Parent | Workers did local checks and deferred `overlap` to the parent. The parent could reuse workers with `send_input` to assign it and pass the input to schedule. |
| Peer | Same ownership. Pricing could send one typed input to schedule, which had to check its inbox. No wake or free text. |
| Claim | The helper posted and deduplicated IDs, then supplied the pricing input automatically. Each `take` selected and claimed one ready check atomically and ran it. Workers repeated until empty. |

UAH ships the parent tools. The fixture used shell commands and a disposable SQLite file to provide the other two options. The audit matched advisory package names to UAH worker IDs. A claim cannot lock a file or detect equivalent tasks with different IDs (`internal/agents/ops.go:270–278,312–362`, `internal/agents/scope_test.go:31–69`, `pilot-lab.py.txt:5–17,26–58,60–95`).

The [audit](pilot-audit.py.txt) recomputed expected diagnoses and receipts. It checked the parent’s `findings.json`, the workers’ replies, the parent’s wait results or notifications, agent IDs and states, shell commands by session, submission and final answer. It summed journal usage and checked it against run summaries (`pilot-audit.py.txt:20–133`). UAH owns task timing and attribution. Core supplies provider usage (`cmd/uah/stream_activity.go:24–36`, `tools/agentbench/bench/parse_uah.go:287–342`, `docs/design/model.md:13–27`).

Times are in seconds. `wall` ends at exit, `verified` at first correct submission. A new check is ready after the first revealing test finishes, or both prerequisites for `slot`. Check columns give the delay until work starts. `idle_ready` counts seconds with a ready, unstarted check and an open worker marked completed, counting overlaps once. Polling keeps a worker marked running, which can favor claims. `last_check`, `non_slot` and `non_overlap` measure the last actual completion including all checks or excluding just the named one (`pilot-audit.py.txt:134–163`).

## Repeat the pilot

**Offline check.** Group [the primary rows](pilot.csv) by `load` and `arm`. Compare medians of `verified` and pair runs by `rep`. In the [extra pairs](pilot-rules.csv), compare `rule` and `claim` within each `rep`. Check `passed` before comparing times. The independent [cache check](research.md#three-worker-trial) uses the two `child_first` columns.

**Live check.** For a separately authorized run on macOS, use UAH’s normal sign-in in place (`tools/agentbench/README.md:16–19`), RTK and Python 3 with SQLite 3.35 or later. The script expects Homebrew under `/opt/homebrew`. From the repository root, prepare two disposable directories.

```sh
job=$(rtk proxy mktemp -d /private/tmp/uah-202-pilot.XXXXXXXX)
src=docs/ledger/202-agent-delegation
rtk proxy mkdir "$job/trial"
rtk proxy cp "$src/pilot-run.py.txt" "$job/trial/run.py"
rtk proxy cp "$src/pilot-lab.py.txt" "$job/trial/lab"
rtk proxy cp "$src/pilot-audit.py.txt" "$job/trial/audit.py"
rtk proxy cp -R "$job/trial" "$job/rules"
rtk proxy patch -d "$job/rules" -p0 < "$src/pilot-rules.patch.txt"
```

From `$job/trial` run `rtk proxy python3 -I -B run.py 1 3`. Check the first block before continuing with `rtk proxy python3 -I -B run.py 4 24`. For the separate pairs run `rtk proxy python3 -I -B run.py 1 4` from `$job/rules`. In either directory, `rtk proxy python3 -I -B audit.py` prints only the CSV. Keep raw logs private. Remove the disposable directories after saving the de-identified rows and checking that the teams have stopped.
