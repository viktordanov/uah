# Runtime integration for v1.24

The owner selected the combined Go build for local integration. The tables below describe the measured builds. [Release notes](https://github.com/viktordanov/uah/releases/tag/v1.24.0) · [Runtime view](../RUNTIME-VIEW.md) · [Earlier stages](results.md)

## Library releases

| Library | Commit on main and annotated tag | Main | Tag |
| --- | --- | --- | --- |
| [uah-core v0.13.0](https://github.com/viktordanov/uah-core/releases/tag/v0.13.0) | [`1eafdc1f904d`](https://github.com/viktordanov/uah-core/commit/1eafdc1f904d9e5804e35fe29f05ff6abd890d40) | [CI 50055319828](https://github.com/viktordanov/uah-core/actions/runs/50055319828) | [Release 50055807608](https://github.com/viktordanov/uah-core/actions/runs/50055807608) |
| [uagent v0.10.1](https://github.com/viktordanov/uagent/releases/tag/v0.10.1) | [`1eaf01a8fb67`](https://github.com/viktordanov/uagent/commit/1eaf01a8fb67384a0a7914b11700e5e91466f42a) | [CI 50055360532](https://github.com/viktordanov/uagent/actions/runs/50055360532) · [Memoria 50055360256](https://github.com/viktordanov/uagent/actions/runs/50055360256) | [Memoria 50055645988](https://github.com/viktordanov/uagent/actions/runs/50055645988) |

All five workflows passed on the first attempt. The [core release](https://github.com/viktordanov/uah-core/releases/tag/v0.13.0) includes four runner archives. Each matched its GitHub digest and `SHA256SUMS`. Each contained the matching license and one executable for its advertised OS and architecture. Only the macOS arm64 runner was executed here.

The public Go proxy resolved each tag to the commit above. The first uagent checksum lookup returned HTTP 404. A retry passed with verification enabled. The downloads matched all 230 core and 51 uagent Go files and module manifests in the trial. The [module manifest](../../../go.mod) and [checksums](../../../go.sum) changed only for these two libraries in the pin commit. `go mod verify` passed. No workspace or replacement is required.

## Application checks

The pin commit is `1eafc1b4`. Commit `1eafbf5f` adds its Memoria baseline. Both follow `ledger/P16-scale` at `1eaf6823` on the local integration branch `ledger/192-release-124`. UAH was checked with Go 1.27.5 on macOS arm64.

- **Clean clone.** `GOWORK=off GOFLAGS=-mod=readonly` passed the full build and uncached tests across 58 packages with tests. An initial clone under `/tmp` had a sandbox fixture failure and three dry-run servers inherited a parent workspace. Moving the clone outside both locations fixed the setup without code changes. See the [clone requirements](../../releasing.md#2-pin-and-test).
- **Integration.** Build, vet, the uncached race suite across the same 58 packages and golangci-lint v2.15.0 for macOS and Linux passed. The local packaging rehearsal verified the checksums, target formats, licenses and notices for all four archives. The unpacked macOS arm64 application reported `uah version v1.24.0` and both released library versions.
- **Behavior.** Four workers per build resumed 10,002 records each and sent two prompts over each of OpenAI HTTP, Codex HTTP and Codex WebSocket. The preview and pinned build agreed on every request hash. The scripted demo verified 904 streamed chunks, matching stdout and file output for a goal, two command results during compaction, restart and a long resume.
- **Recovery.** The 18 interrupted session cases passed with the earlier P11 and P12 executables and the downloaded macOS arm64 runner. Both directions preserved two completed outputs over two reopens with no repeated writes. The cases include a torn record and the interval before the next durable marker.

## Matched benchmarks on the pins

The [standalone samples](trial/release-core.csv) cover the same 12 core benchmarks at v0.12.0 and v0.13.0 with five observations per case. The four benchmark functions are unchanged. Median allocation for resuming 1,000 rounds fell from 14.95 MB to 7.50 MB. For 90 runs it fell from 148.59 MB to 104.53 MB. WebSocket frames took the same number of allocations. Some request encoding times were higher, up to 12% in the short cases. See the [benchmark commands](measurement.md#repeat-the-measurement).

All 22 scenarios had matching record and run counts and the same 430 metrics. The [comparison tool](../../../tools/perf/perf/compare.go) flagged no regression on the medians of four groups per build. Each group ran three repetitions. The [initial runs and all eight groups](trial/release-scenarios.csv) use the [same test server and accounting](trial/method.md#release-pin-comparison). Only the eight alternating groups share a recorded history. The start is `1eaf9e32` and the pinned build is `1eafbf5f`. This comparison has a different baseline from the v1.23.3 worker test below.

| Large workload | Start | Pinned | Range across groups, start → pinned |
| --- | ---: | ---: | --- |
| Resume to first request, ms | 277.9 | 194.0 | 266.9–286.7 → 181.1–199.3 |
| Resume allocations, MiB | 256.3 | 133.0 | 256.1–256.3 → 133.0–133.1 |
| First paint, ms | 33.97 | 34.00 | 33.86–34.06 → 33.87–34.05 |
| Scroll p95, ms | 1.40 | 1.38 | 0.34–1.63 → 0.34–2.70 |
| Four-request turn, ms | 580.9 | 495.4 | 554.6–620.8 → 490.1–510.2 |
| Turn allocations, MiB | 360.8 | 178.8 | 360.7–360.9 → 178.7–178.9 |
| Fork allocations, MiB | 1301.2 | 782.3 | 1300.8–1301.3 → 781.9–782.6 |
| Whole fork, ms | 1078.9 | 902.1 | 1060.5–1124.4 → 855.4–928.4 |
| Extra live heap after three turns, MiB | 31.64 | 0.37 | 31.63–31.64 → 0.36–0.37 |
| Peak heap in the memory scenario, MiB | 188.5 | 111.4 | 179.0–191.9 → 106.2–125.5 |

The large history held 10,002 records spanning 197 runs. Rewritten temporary paths made the expanded logs 38.55–38.58 MiB. Request counts matched in all eight groups. The large turn sent four requests totaling 78.77 MiB on each build to two decimal places. Both appended 53 records. Progress event counts varied slightly. The pinned build recorded one fewer session sync in both the large resume and the large turn. The three-turn live heap figure measures the change from a newly opened session after collection. It excludes process overhead.

In separate allocation profiles, the share attributed to `operation.DecodeShellState` during resume fell from 55% to 16%. The cumulative share for `embedded.createFork` during the full fork fell from 23% to 1%. These single-run profiles help locate the difference. Their samples overlap other functions and cannot be added.

### Checking the initial alerts

The three independent recordings differed in size. The first comparison with `start` exited 3 on small TUI CPU, medium maximum scroll time and short-turn wakeups. The comparison with local main also flagged short-fork wakeups. One initial agent group made seven requests instead of eight. Each of the eight matched groups made eight.

- The worst scroll occasionally cost about a frame (32 ms) on both builds. The p95 ranges overlap.
- Small TUI CPU rose from 68.6 to 84.9 ms and short-turn wakeups from 967.5 to 1,104.5 in the eight groups. Short-fork wakeups went from 557.5 to 551. We repeated just the three short cases with `-run '^(tui|turn|fork)/small$' -count 3` on the same history. In that repeat small TUI CPU was 72.4 → 77.4 ms with overlapping ranges. Short-turn wakeups were 1,074.5 → 989 and short-fork wakeups were 496 → 492. These differences are too variable to support a speed claim for short sessions.
- Every idle sample emitted zero terminal bytes, views and updates. The five-run cleanup check ended with zero net goroutines and connections in each group.

Group medians for that last check, in execution order within each build. The order was ABBABAAB, where A is `start` and B is `final`.

| Short case | Start | Pinned |
| --- | --- | --- |
| TUI CPU, ms | 70.9, 73.9, 70.1, 83.8 | 75.2, 80.1, 79.6, 72.4 |
| Turn wakeups | 1,132, 1,017, 1,163, 942 | 883, 1,078, 942, 1,036 |
| Fork wakeups | 555, 462, 448, 530 | 456, 505, 492, 492 |

## From v1.23.3 to the combined preview

On 17 December 2026 the [process test](../../../tools/perf/README.md#compare-concurrent-processes) compared v1.23.3 (`1eaf6ca2`) with UAH `1eafcd6c` built with the two library revisions above. Sixteen processes each resumed a private copy of a generated history and sent two prompts. A local HTTP server compared the request hashes for each worker and turn. They matched. These tests used no live inference.

| Total for 16 processes | 10,002 records each, v1.23.3 | Preview | 108 records each, v1.23.3 | Preview |
| --- | ---: | ---: | ---: | ---: |
| Idle after second answer, MiB | 1,381.9 | 414.4 | 350.8 | 306.5 |
| First peak, MiB | 2,455.2 | 1,683.0 | 348.7 | 304.4 |
| Second peak, MiB | 3,016.0 | 1,701.1 | 372.3 | 320.0 |
| CPU through exit, s | 12.21 | 8.71 | 2.26 | 2.06 |
| First prompt to last answer, ms | 501.9 | 395.0 | 186.5 | 183.3 |
| Second prompt to last answer, ms | 506.0 | 381.1 | 164.7 | 158.7 |

These are medians of four groups per build on an Apple M4 Max running Go 1.27.5 with `GOMAXPROCS=2` per worker. In [the samples](trial/release-workers.csv), A is `before` and B is `after`. The order was BAABABBA for each size. `IdleMiB` and `FinalMiB` are the sums of physical footprints two seconds after the first and second answers. Sampling can miss brief peaks. CPU excludes the parent and local server. The Mac reported battery power during the short-session groups. Treat small timing differences as inconclusive.

To repeat, use the [current driver](../../../tools/perf/perf/instances_internal_test.go) with absolute paths to both binaries. Repeat with `-instances-size small`. The [earlier measurements](results.md) and [concurrent worker trials](../../design/P16-scale/README.md) compare intermediate builds on different recordings. Their percentages do not add to these results.

```sh
GOWORK=off GOMAXPROCS=2 go test -mod=readonly -count=1 -v \
  -run '^TestConcurrentInstances$' ./tools/perf/perf -args \
  -instances-before "$RELEASE" -instances-after "$CANDIDATE" \
  -instances-transport openai -instances-size large -instances 16
```

### Recheck after #19 and #20

On 17–18 December 2026 we repeated the [process comparison](#from-v1233-to-the-combined-preview) against local main at `1eaf4494`. We built both v1.23.3 and main with Go 1.27.5, `CGO_ENABLED=0`, `GOWORK=off`, `-trimpath`, `-buildvcs=false` and `-ldflags '-s -w'`, setting the version on each binary. We used the same M4 Max on AC, the same driver for both builds, two Go processors per worker and the same group order. The [16 accepted groups](trial/release-recheck.csv) contain 512 scripted requests. All body hashes matched by size, worker and turn.

| All 16 workers | 10,002 records each | 108 records each |
| --- | ---: | ---: |
| Before the first prompt, MiB | 362.6 → 327.4 | 286.2 → 251.4 |
| Idle after one answer, MiB | 1,173.1 → 408.9 | 339.8 → 299.2 |
| Idle after two answers, MiB | 1,394.2 → 415.2 | 347.8 → 310.3 |
| Peak during first turn, MiB | 2,472.7 → 1,663.8 | 349.0 → 305.9 |
| Peak during second turn, MiB | 3,049.3 → 1,698.4 | 372.6 → 320.9 |
| Total CPU through exit, s | 12.05 → 8.54 | 2.13 → 1.82 |
| First prompt to last answer, ms | 555.1 → 426.9 | 198.8 → 177.0 |
| Second prompt to last answer, ms | 599.3 → 427.4 | 177.9 → 142.0 |

The columns compare v1.23.3 → `1eaf4494`. In the long case the workers used **70% less memory** after the second answer and **29% less CPU** through exit. The idle footprint fell by 979 MiB across 16 processes. The values above and the earlier trial come from different recordings. Compare builds within a trial.

One additional long comparison crossed local midnight. All 32 request hashes changed in its fifth group. The [session environment](../../../internal/instructions/environment.go) includes the local date. We discarded that entire comparison and reran all eight groups after midnight with the original equality checks. Avoid crossing midnight when repeating the test.

### Final comparison with v1.23.3

On 18 December 2026 the [same test](../../../tools/perf/README.md#compare-concurrent-processes) compared v1.23.3 (`1eaf6ca2`) with the release commit (`1eaf6b73`, including #21 and uah-core v0.14.0). Both macOS arm64 binaries used Go 1.27.5, `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false` and the release linker flags. The M4 Max was on AC power. The driver used four Go processors and each worker used two.

These are medians of [four groups per build and history size](trial/release-final.csv). Each group ran 16 workers with the OpenAI HTTP loopback server and two prompts per worker. Within each size, all eight groups sent identical request bodies by worker and turn. Memory is the sum of macOS physical footprints. Peak readings can miss short spikes. Turn time ends at the last answer in the group. CPU includes startup through exit.

| All 16 workers, v1.23.3 → v1.24.0 | 10,002 records each | 108 records each |
| --- | ---: | ---: |
| Before the first prompt, MiB | 361.3 → 325.0 | 286.1 → 251.0 |
| Idle after one answer, MiB | 1,426.3 → 403.3 | 341.5 → 299.1 |
| Idle after two answers, MiB | 1,648.6 → 411.3 | 352.6 → 306.1 |
| First turn peak, MiB | 2,776.1 → 1,682.3 | 349.3 → 306.6 |
| Second turn peak, MiB | 3,316.2 → 1,748.9 | 374.5 → 322.1 |
| First turn, ms | 551.7 → 406.3 | 194.3 → 167.0 |
| Second turn, ms | 556.6 → 407.7 | 165.9 → 161.4 |
| Total CPU, s | 13.24 → 9.84 | 2.33 → 2.16 |

Long sessions used 75% less memory after two answers and 26% less CPU. Short sessions saved 13% and 7%. The [earlier comparison](#recheck-after-19-and-20) in the release notes used a separate fixture and an earlier build. Compare values within each run. These figures do not predict model response time.

A separate two-turn check used four workers on each of OpenAI HTTP, Codex HTTP and Codex WebSocket. The HTTP and WebSocket requests matched byte for byte except for the [streaming zstd encoding](results.md). For Codex HTTP the raw hashes differed as expected. A temporary diagnostic in the test server also hashed the bytes immediately after decompression. All eight decoded requests matched. The WebSocket check verified the same connection and previous response ID on the follow-up.

## Application release

| Component | Commit | Checks on main | Tag |
| --- | --- | --- | --- |
| [uah-core v0.14.0](https://github.com/viktordanov/uah-core/releases/tag/v0.14.0) | [`1eafb2de`](https://github.com/viktordanov/uah-core/commit/1eafb2de40c3aee03aa9783faeed89e8ce8b23a0) | [CI](https://github.com/viktordanov/uah-core/actions/runs/50180804426) | [Release](https://github.com/viktordanov/uah-core/actions/runs/50181228868) |
| [UAH v1.24.0](https://github.com/viktordanov/uah/releases/tag/v1.24.0) | [`1eaf6b73`](https://github.com/viktordanov/uah/commit/1eaf6b73283f2769ffaa4fc8772558fdfd83a192) | [CI](https://github.com/viktordanov/uah/actions/runs/50184679817) · [Memoria](https://github.com/viktordanov/uah/actions/runs/50184679837) · [Tasks](https://github.com/viktordanov/uah/actions/runs/50184679780) | [Archives](https://github.com/viktordanov/uah/actions/runs/50185776639) · [Memoria](https://github.com/viktordanov/uah/actions/runs/50185776760) |
| [uagent migration notice](https://github.com/viktordanov/uagent/blob/1eaf9edc05213ef72b7551ac936ecc7595c78189/README.md) | [`1eaf9ed`](https://github.com/viktordanov/uagent/commit/1eaf9edc05213ef72b7551ac936ecc7595c78189) | [CI](https://github.com/viktordanov/uagent/actions/runs/50184758436) · [Memoria](https://github.com/viktordanov/uagent/actions/runs/50184758509) | [v0.10.1](https://github.com/viktordanov/uagent/releases/tag/v0.10.1) remains the last release |

- The [first core run](https://github.com/viktordanov/uah-core/actions/runs/50179496485) found a mistaken recovery assertion. The saved input also reproduced on v0.13.0. The [regression test](https://github.com/viktordanov/uah-core/commit/1eafb2de40c3aee03aa9783faeed89e8ce8b23a0) now expects one unknown outcome for each interrupted call and no repeat execution. Production behavior stayed the same. The fixed commit passed all seven jobs.
- The public Go proxy resolved v0.14.0 to `1eafb2de`. The [application pin](https://github.com/viktordanov/uah/blob/v1.24.0/go.mod) has no local replacements or separate uagent module. Both standalone programs and the embedded CLI executed a scripted tool call on macOS arm64. This exercised local responders and synthetic histories. No live desktop action or live model was required.
- The fresh clone and race suite each passed 59 packages with tests. The isolated test environment needs Node on `PATH` for two agentbench fixtures. After restoring that path both full runs passed. `go vet`, golangci-lint v2.15.0 on Darwin and Linux, all 41 documentation checks and the packaging rehearsal passed.
- All four core archives matched `SHA256SUMS`. All four application archives matched their individual sidecars. GitHub digests, contents, license files and build targets matched for both releases. GitHub used Go 1.27.4 for UAH. Local measurements used 1.27.5. The binaries differ, with the same modules and build flags for each target. The published macOS arm64 CLI passed the scripted tool check. CI executed the x86-64 Linux binary.
- The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eafcdee039ee313ac6b6f6a2f5bcf8b15a35dfa) passed strict audit, upgrade from 1.23.3 and `brew test`. The installed macOS arm64 binary matched the published download byte for byte.
- Arch built `uah-bin 1.24.0-1` on x86-64. At handoff only `PKGBUILD` and `.SRCINFO` were staged for the [maintainer’s signed commit and push](../../releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push).
- The [uagent repository](https://github.com/viktordanov/uagent) was archived after verifying the migration notice and both replacements. It retains all 21 tags. The compatibility experiment at `1eaf013` stays local.

### Time spent on the release checks

The local checks used four Go processors. These durations overlap. The hosted runs include queue time and needed no reruns.

| UAH check | Elapsed |
| --- | ---: |
| Clean build and full tests | 4 s + 3 min 17 s |
| Full race suite | 3 min 50 s |
| Vet, macOS lint, Linux lint | 21 s, 22 s, 64 s |
| Local archive rehearsal | 1 min 54 s |
| Main CI, agentbench tasks, documentation | 6 min 33 s, 2 min 16 s, 8 s |
| Tag archives and documentation | 3 min 56 s, 12 s |
| Homebrew audit, upgrade and test | 7 s + 5 s + 2 s |
| Arch build and staging | 11 s |

Main CI and the tag build took about ten and a half minutes in sequence. Check the package repositories and rehearse the recipes during that wait. Generate the final recipes from the published downloads, then run the two package checks in parallel.
