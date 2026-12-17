# P11 · Running many UAH processes

[Integration checks](../../ledger/192-runtime-integration/release-checks.md) · [Run the comparison](../../../tools/perf/README.md#compare-concurrent-processes) · [Methods and raw samples](method.md) · [Local trial](../../ledger/192-runtime-integration/handoff.md#try-it)

**Sixteen workers with long histories used 1.12 GiB less memory at idle than on v1.23.3.** The largest savings came from releasing completed runs. For short-lived commands, deferring Unicode tables cut startup by about 12 ms.

Each row has four groups per build. Each worker resumes its own copy of a synthetic session and answers two prompts through `uah exec --stdin`. The tables show group medians on one Mac, before → after. Each experiment has its own observations for the updated preview.

## Compared with v1.23.3

With 16 long histories the updated group used **73% less memory at idle**, **35% less at the second peak** and **25% less CPU**. The second round finished 132 ms sooner. This comparison includes all v1.24 work since the release. [Release samples](trial/release.csv)

| Workers × records each | Idle MiB after turn two | Idle saving | Turn two peak MiB | Turn two ms | Total CPU ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| 16 × 108 | 350.8 → 305.9 | 13% | 378.1 → 325.4 | 225.7 → 218.1 | 2500.4 → 2294.2 |
| 8 × 1,995 | 291.9 → 195.4 | 33% | 459.9 → 344.9 | 189.1 → 165.1 | 2179.7 → 1753.3 |
| 4 × 10,002 | 334.0 → 104.1 | 69% | 734.1 → 440.0 | 351.5 → 286.9 | 2729.6 → 2075.5 |
| 16 × 10,002 | 1572.4 → 420.5 | 73% | 3340.7 → 2186.6 | 621.3 → 489.2 | 13876.3 → 10470.9 |

**Budget for active peaks.** After settling, each long-session worker here cost about 26 MiB on average. A simultaneous second turn for 16 workers still reached 2.14 GiB. Additional tools and model traffic can change that figure.

### What stays after 32 turns

Eight workers each ran 32 turns on 1,995-record histories. The updated workers used **20% less CPU overall**. Their combined idle footprint stayed near 185 MiB. Both builds used less than 1 ms of CPU across the group during each final five-second wait. [Sustained samples](trial/steady.csv)

| Group median | v1.23.3 | Updated preview |
| --- | ---: | ---: |
| Idle MiB after turns 1, 16 and 32 | 254, 283, 282 | 187, 189, 184 |
| Highest sampled MiB | 507 | 382 |
| Time answering 32 prompts per worker | 3.53 s | 3.06 s |
| Total CLI CPU | 21.04 s | 16.93 s |

Each of the eight groups sent 256 requests with the same set of body hashes, including duplicate counts. These sessions used a fixed model, stable tools and synthetic replies. Longer runs, large tool outputs and real provider connections can behave differently.

## Compared with the first preview

This second experiment compares the first v1.24 preview (`1eafff50` + core `1eafc93`) with the updated preview (`44636c25` + core `1aad564`) on the same Mac. [Samples](trial/instances.csv)

| Workers × records each | Idle MiB after turn two | Idle saving | Turn two peak MiB | Turn two ms | Total CPU ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| 16 × 108 | 347.0 → 309.5 | 11% | 361.3 → 324.9 | 221.6 → 223.4 | 2515.9 → 2184.3 |
| 8 × 1,995 | 248.2 → 189.5 | 24% | 391.4 → 334.4 | 166.6 → 170.5 | 1791.6 → 1733.9 |
| 4 × 10,002 | 211.0 → 103.2 | 51% | 587.7 → 469.7 | 303.9 → 305.1 | 2282.5 → 2185.5 |

The memory figures cover the whole group. The peak is the highest simultaneous sample. Turn time runs until the last worker answers. CPU covers both turns, launch and exit. The second turn took 1–4 ms longer in these groups. Four busy workers still touched about 470 MiB together during the second turn and 553 MiB during the first.

**Back-to-back work.** Eight medium workers each answered eight prompts without an idle pause between replies. The group took 1.055 → 1.052 s of measured turn time, peaked at 418 → 373 MiB and settled at 247 → 199 MiB. Every group sent the same request lengths. [Burst samples](trial/burst.csv)

These local replies exclude model inference and internet latency. Total CPU varied across measurements. Two early medium batches cost 7–8% more CPU, a same-binary control differed by 2.3%, and the final pair cost 3% less. Every comparison between different builds showed lower idle memory. Treat CPU and latency as workload-specific. [Controls](method.md#isolate-each-change)

## Where the savings come from

| Owner | Change | Behavior to preserve |
| --- | --- | --- |
| [Subagent tools](../../../internal/engine/embedded/tools.go) | A parent's settings callback captures only its settings and mode. It used to retain the entire run. | A child still sees the current settings. A finished run is collectible. |
| [Context usage](../../../internal/contextusage/snapshot.go) | After tools stop, the latest request becomes per-item byte counts, digests at rewind boundaries, the system prompt and tool definitions. | The advisor and patch rules see the live exchange. The idle meter can still price items and rewind. A late close cannot replace a newer request. |
| [Idle transport](../../../internal/engine/embedded/memory.go) | At the existing one-second idle check, UAH clears the shared input cache and asks core to replace the socket's input with a digest. | The connection stays open. Busy sockets are skipped. The next request must match the prefix to continue. No extra timer or worker. |
| [Session reader](../../../internal/sessionfile/sessionfile.go) | Borrow each buffered line and decode once. A resumed child stops scanning when it finds its note. | Keep newline commit rules, the existing large-line behavior and the legacy decoder for ambiguous input. |
| [Terminal dependency](../../../go.mod) | `go-runewidth` v0.0.30 initializes most width tables on demand. | Text and terminal cells should remain identical. No new dependency or configuration. |

### Costs and limits

- **Context.** With 10,002 records, three streamed turns left 26.90 → 0.69 MiB of extra live Go heap above an already open session. This is a separate measurement from the process totals. The snapshot still grows with the number of items.
- **Sockets.** With 16 MiB of input, median idle heap attributable to a socket fell from 16,814,656 to 28,992 bytes. Active append stayed near 5.3 ms. The first idle release cost 5.0 ms and the next continuation took 18.2 → 24.1 ms. The following release reused its digest. All four follow-ups remained incremental in every sample. Large inputs above the existing cap were already bounded.
- **Child resume.** Finding an early note in a large history took 77.1 ms → 17.1 µs. A missing note still scans the file, taking 74.5 → 29.9 ms. Reading the full page went from 71.8 → 28.7 ms and from 106.3 to 29.8 MB allocated.
- **Terminal.** In a separate comparison changing only the indirect dependency, `uah tool --help` took 24.9 → 12.5 ms. Sixteen small workers saved 33 MiB at idle. The TUI's first paint stayed near 34 ms. A width lookup can still initialize the remaining tables.

## Keep the Go implementation

A small Rust scanner read the same in-memory log in 17.0 ms versus Go's 27.6 ms. At the first external input the gap was 1.6 µs. Neither prototype performed the whole operation. The production reader can stop as soon as it finds the note. A second toolchain and a new process or native interface would complicate the cross-platform Go builds. Keep the Go path. Revisit Rust if profiling identifies a frequent full scan that dominates total worker CPU and a complete integration can preserve compatibility. [Experiment](method.md#rust-probe)

## Verification

- **UAH** · A fresh race run against the paired core passed all 58 packages with tests. A long temporary path wrapped the warning in an editor test. `2418dd19` makes the test wait for a stable part of the warning and check the ending across lines. Four focused runs passed before the full rerun. The read-only build and both lint targets passed. `go mod verify` passed with both the tracked pins and a scratch module file pointing at local core. Tidy and vet also passed with the scratch file.
- **Core** · All 21 packages with tests passed a fresh standalone race run. Formatting, vet and the runner build passed. The embedded engine matched the separate runner, resumed its saved session and recovered interrupted commands in both directions.
- **Trial** · Isolated terminal runs covered `/btw` follow-ups and return to the main conversation on short and long histories. The goal output matched the file. The compaction test kept both tool results exactly once through restart. The 197-run resume used one model request.
- **Portability** · The CLI built with CGO disabled for macOS and Linux on arm64 and amd64. Only the macOS arm64 build ran here. The other three checks verified the binary formats.
- **Scope** · Synthetic sessions, loopback services and local checks only. No live account, owner session or desktop input. This follow-up used focused regression checks and a local code review. No additional paid review or public CI run. See the [handoff](../../ledger/192-runtime-integration/handoff.md#release-only-after-approval) for the remaining release checks.
