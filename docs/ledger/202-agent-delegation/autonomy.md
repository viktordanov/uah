# Who changes a UAH team's plan?

## Summary

**Workers can agree on a split themselves and still repeat the work.** In [two follow-ups](#when-the-workers-chose), both pairs proposed regional ownership. One peer explicitly accepted. Both pairs read every file twice across the team. Neither negotiated a handoff after the deployment changed.

In the [first six runs](autonomy-results.csv), parents controlled the split. All three open teams chose routing and unit conversion. Both workers independently reported every failure in both snapshots. The other three teams started with one region per worker. Their parents covered new routes. All eight teams got both snapshots exactly right.

## What must be done

**Keep the parent responsible for coverage.** For independent review, two complete answers may be worth the overlap. For speed, try asking the team to choose one owner per finding and flag unowned work. Compare that brief with the same open objective while introducing a change during active work. Count missed findings, repeated diagnoses and accepted worker proposals. These results leave the value of a shared queue open. No runtime change.

## Who found the new work?

The [first pilot](pilot.md#controls-and-checks) supplied all potential checks. Here the team had to predict which live endpoints would emit the wrong lease duration and by how much. The first snapshot had six live endpoints. The update activated a batch pool, redirected shared feeds and added routes outside both regions. One reader capped the result and a test pool stayed offline. A change to a feed alone did not establish a failure (`autonomy-run.sh.txt:12–103`).

Only the initial assignment differed. The open brief said “Your team decides how to divide the work.” The other specified north and south, with the parent integrating. Both allowed everyone to revise the plan and suggest work. Both required two fresh workers, a draft after both reports and a final prediction without grader feedback. The fixture offered the same search, reads and optional shared notes on every run (`autonomy-run.sh.txt:110–145,155–163`).

I compared the parents' first briefs and follow-ups with each worker's commands and reports. I counted a change of owner only when someone took on different work or another participant acted on a proposal. Reading another region's files alone showed access.

| Pair | Open objective | Assigned regions |
|---|---|---|
| 1 | The parent asked both workers to repeat their original checks. Each found all five failures. | The parent explicitly reserved the new routes. Both workers read the new file and reported only their regions. The parent added `retry` and `spool`. |
| 2 | One worker suggested checking effects on the shared `mirror` feed. The parent repeated the original split. Both workers found all four failures. | The north worker searched for `extra` and read `restore.go` before the parent. Neither worker reported the new failures. The parent added `retry` and `archive`. |
| 3 | Both workers followed the two diversions and found all six failures. | After the draft the parent read the seven updated files and submitted all six findings alone. This was the fastest run. |

Workers requested `restore.go` first in four of six runs. No team posted or read a note. All 22 worker reports arrived. The ten follow-ups came from parents. The update waited for the initial reports, so idle workers needed a parent message to resume. This limits the opportunity to observe worker initiative. UAH's own guidance also asks parents to plan before delegating. The notebook was a fixture, with no automatic wake (`internal/agents/prompt.go:26–44,116`, `internal/agents/ops.go:270–278,312–328`, `autonomy-audit.sh.txt:25–63`, `autonomy-results.csv:2–7`).

## Time and resources

Each row covers three teams. Times are median seconds from launch through successful submission and process exit. Counts sum parents and workers. A read counts one filename requested, including shared dependencies. The open teams each read every file three times per snapshot. Only the worker reports establish repeated diagnoses.

| Brief | Submit | Exit | File reads | Requests | Uncached input | Cached input | Output |
|---|---:|---:|---:|---:|---:|---:|---:|
| Open | 42.75 | 47.77 | 117 | 72 | 50,217 | 457,158 | 5,535 |
| Regions | 40.31 | 45.46 | 92 | 72 | 40,793 | 461,425 | 4,188 |

The regional teams submitted 5.29, 1.26 and 15.09 seconds sooner in pairs 1–3. The largest gap includes a parent skipping both follow-ups. Three variants of one small, read-only problem cannot separate strategy from run order, cache reuse or provider latency. Solo work, concurrent edits and billed cost remain untested.

## When the workers chose

Two fresh teams repeated cases 1 and 3. Workers got identical goals and bounds except for labels A and B. The parent only launched, waited and submitted. Once both workers read draft source, the next ordinary read exposed the update. Each call could read two files. The draft stayed available (`autonomy-active.patch.txt:29–46,71–74,92–99`).

| Case | What the workers did | First updated source for both / first finish, seconds | Submit / requests |
|---|---|---:|---:|
| 1 | A proposed north and offered B south plus other routes. B read the note, accepted and reported those routes. A still returned every finding. | 21.83 / 32.16 | 43.73 / 26 |
| 3 | Both read empty notes and independently proposed complementary regions 0.21 seconds apart. Both added the new `archive` and `spool` failures to their scope. Each returned every finding. | 34.24 / 51.14 | 63.66 / 32 |

Despite a simultaneous launch request, B started 5.49 seconds later in case 1. In case 3 they started within a millisecond. Both pairs used notes, but nobody read the final posts. In the [timeline](autonomy-active.csv), `read2` means two notes returned. Each worker read all six draft and seven updated files. The changed brief, timing, tools and submission rules preclude a speed comparison with the first six (`autonomy-active.csv:2–3`, `autonomy-active.patch.txt:115–119,143–183`).

## Repeat the check

Study base `viktordanov/uah@1eaf7d44`, 2026-12-22. The installed UAH v1.24.3 reported no exact revision and linked uah-core v0.16.0. All runs used `openai-codex`, `gpt-6.3-astra`, medium effort, adaptive effort off and standard service. UAH owns delegation and timing. Core supplies provider usage (`docs/design/model.md:13–27`, `tools/agentbench/bench/parse_uah.go:287–342`).

**Offline.** Copy the [runner](autonomy-run.sh.txt) and [audit](autonomy-audit.sh.txt) into fresh scratch as `run.sh` and `audit.sh`. With macOS Bash, Go 1.27 and jq 1.8, run `rtk proxy bash run.sh` there without arguments. This executes the pristine Go programs locally. Remove values equal to 420, 540 or 660 seconds for pairs 1, 2 or 3 respectively when comparing `key/<pair>-draft` and `key/<pair>-latest` with the CSV. Regeneration matched all six keys. On a copied run, a wrong draft and an extra final finding both failed grading.

**Live, with separate authorization.** Run `rtk proxy bash run.sh 1` through `6` serially, checking each exit. The runner uses normal sign-in in place, private homes, a 110-second timeout and one attempt per request (`autonomy-run.sh.txt:164–191`). Run `rtk proxy bash audit.sh` to print the CSV. Keep the local trace private. The audit compares worker replies with delivered results, checks completion at both submissions and reconciles journal usage against all run summaries. All 144 requests succeeded on the first attempt (`autonomy-audit.sh.txt:46–93`).

For the [follow-up](autonomy-active.patch.txt), apply `rtk proxy patch -p0 < autonomy-active.patch.txt` to fresh copies of both scripts before offline preparation. Only runs 1 and 2 apply. All 58 requests succeeded on the first attempt. The audit matches worker labels, commands and arguments against fixture records (`autonomy-active.patch.txt:154–183`).
