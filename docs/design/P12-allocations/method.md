# Measuring allocation pressure

[Results](README.md) · [P11 worker setup](../P11-many-instances/method.md) · [Perf scenarios](../../../tools/perf/README.md)

2026-12-17 · macOS arm64, Apple M4 Max, Go 1.27.5. Run one comparison at a time with two build jobs. Use `GOMAXPROCS=2` per worker except in the scheduler control. Some groups ran on battery. Treat small time differences as noise. All workloads used disposable homes, generated records and scripted loopback replies.

## Build the pair

Use UAH `76f554c8` and uagent v0.10.0 throughout. Make a Go workspace for each core checkout. Build the ordinary CLI from the same UAH source in all cases.

| Series | uah-core | What it tests |
| --- | --- | --- |
| A · before | `1aad564` | Previous P11 preview |
| D · selected | `1eaff0b` | Reuse the record envelope, trim the append cache and unescape shell output in bounded stack space |
| B · experiment | `1eaf107` | Also recycle duplicate terminal outputs while replaying the log |
| C · diagnostic | B with the original shell decoder | Separate the effects of shell decoding and replay buffers |

**The local trial is D.** Branch tip `1eafdc1` has the same production sources as `1eaff0b` and adds the interleaved recovery test. The delivered runner and CLI were built from this tip. All four keep the original provider encoder.

```sh
GOWORK="$WORK" go build -mod=readonly -p 2 \
  -ldflags '-X main.version=v1.24.0-dev.allocation' -o "$BIN" ./cmd/uah
```

The [shared recording procedure](../../ledger/192-runtime-integration/trial/method.md#controls-with-the-same-recorded-inputs) freezes the two synthetic seed turns. Build `./tools/perf` with `recorded.patch` and leave `UAH_PERF_RECORDED` unset for the first run. In a disposable home with an empty scratch directory, create one recording for all comparisons.

```sh
TMPDIR="$SCRATCH" "$PERF" -keep -count 1 \
  -run '^(load/large|turn/large|memory/large|fork/large|tui/medium|tui/large)$' \
  -out "$SCRATCH/seed.json"
set -- "$SCRATCH"/uah-perf-*/record
export UAH_PERF_RECORDED="$1"
```

Use the same recording for both builds. The CLI drivers take the saved `02-tui-medium` or `03-tui-large` directory and the two binary paths. The store uses `01-load-large/home/.uah/sessions`. New recordings have different IDs, times and paths. Compare within a recording.

| Input | SHA-256 |
| --- | --- |
| Seed session | `66876ba0d7070a348a4c34f9207ab545f8769248add44c235c625cae641acfb9` |
| 38.2 MiB log for the standalone store | `7ddcdb55294ab24ab75913dd67546a37f1c321af157d2436c41e8c7c3ce87c38` |

The probe and patch names below refer to the original local trial kit. The linked CSV files preserve the measurements. For a new comparison, start with the [concurrent process test](../../../tools/perf/README.md#compare-concurrent-processes) and apply any extra instrumentation to disposable copies or Go build overlays. Keep the measurement code out of the CLI you try. Never use a real session for these tests.

## Selected build

Compare A with D in the three tables below. Each uses the same scripts, settings and recording as the corresponding A and B experiment described later. In these three files `trial` and `after` mean D. The remaining paired files compare A with B unless stated otherwise.

| Samples | Procedure |
| --- | --- |
| [Workers](trial/lean-workers.csv) | Two-prompt CLI groups with per-process allocation counts |
| [Store](trial/lean-store.csv) | Store retention and ten full restores per process |
| [Streamed turns](trial/lean-turns.csv) | Three and twelve turns in separate fresh processes |

## Concurrent workers

Use four groups per build and compare medians. Run in BAAB ABBA order for B against A and DAAD ADDA for D against A unless the procedure specifies another order. A single group has its own startup and a clean copy of each session. MiB means 1,048,576 bytes.

- [Concurrent CLI](trial/workers.csv) · Build both CLIs with `counters.patch` and the test driver with `recorded.patch`. Follow the [process test](../../../tools/perf/README.md#compare-concurrent-processes) for 16 small, eight medium and 16 large histories. Read `TotalAlloc`, `Mallocs` and `NumGC` once before exit. Average those counters across workers inside each group. Each worker replies twice, with a two-second idle window after each answer. Sample the group's physical footprint every 10 ms while working. A sample can miss a shorter peak. CPU sums the children's user and system time and excludes the model server.
- [Request equality](trial/identical.csv) · Run `steady.py` with the medium fixture and the two ordinary CLIs. Each of eight workers answers 32 prompts. The idle columns correspond to turns 1, 16 and 32. Use `four.py --short` for two workers and four turns on the large fixture, pausing at 1, 2 and 4. The recorded values are three seconds after replies at the first two pauses and seven seconds at the end. Compare sorted pairs of request length and SHA-256 of the entire body. This allows different worker arrival order. The concurrent CLI test above checks response text, request counts and sizes only.
- [Rapid large turns](trial/long3.csv) · `long3.py` has eight workers each answer three prompts without pauses. Sample idle two and five seconds after the last answer. Use the same request comparison as the sustained run. The [scheduler control](trial/normal.csv) uses `normal.py` for four workers and six prompts, with no `GOMAXPROCS` override on workers.
- [CLI heap](trial/idle.csv) · `idle.patch` records Go memory just after the engine returns unused pages. `stats-steady.py` uses two workers, two prompts and a 1.7-second idle window. The Go memory columns use bytes. The last column is the combined footprint of both workers in MiB.

### Idle after four turns

An [initial pair and six repeats](trial/four-early.csv) showed higher idle memory on the large history after two rapid prompts. Those two invocations used different working directories. Their request lengths matched but the hashes differed between invocations. Each invocation matched across builds. The [fresh series](trial/identical.csv) repeated the whole comparison at one path. All eight groups matched there.

- [Heap and footprint](trial/four-heap.csv) · Repeat with `stats-four.py` and `idle.patch`. Read the two workers' combined heap allocation, heap bytes less released pages and physical footprint after turns 1, 2 and 4. The pause here is 2.1 seconds. These diagnostic binaries print counters at each idle release.
- [Eight-turn comparison](trial/sequence.csv) · Run `sequence.py` with two workers, pausing for 1.8 seconds after turns 1, 2, 4 and 8. This compares A and B with two variants of B. C restores the original shell decoder from `1aad564`. D removes replay buffer reuse by using `1eaff0b`. Keep the rest of each build the same and run in the order `ABDCBCADCDBADACB`. Each appears four times.
- [Sixteen workers](trial/crowd.csv) · `crowd.py` runs the same eight-turn sequence with the ordinary A and B CLIs, 16 long histories and a loopback queue for 64 connections. The replies, pause lengths and process sampler are unchanged.
- [Simpler core](trial/pair.csv) · Run `pair.py` with the same large fixture, then B and D. The order is `DBBDBDDB`. D uses an overlay that restores `state.go` and `codec.go` to `1eaff0b` and omits `replay_buffers.go`. These are all the production differences between those core revisions. Within each set of eight groups, check that the size and digest of the requests match.

## Engine and library

- [Embedded](trial/embedded.csv) · Run `tools/perf` once per build per group with `-count 1 -run '^(load/large|turn/large|memory/large)$'`. The last case resumes once, then streams three answers in a process that also serves the scripted model. Read cumulative allocations here. For idle, run [one fresh process](trial/fresh.csv) per `-count 1 -run '^memory/large$'`. The normal `os_mb`, `retained_mb` and `live_mb` metrics show changes from the open session.
- [Three and twelve turns](trial/settled.csv) · Add `settled.patch` to the fresh-process run and set `P12_TURNS` to 3, then 12. Read the absolute footprint at open and after two seconds idle. Look at `settle_charged` for macOS footprint, `settle_total` for Go memory less released pages and `end_live` for the live heap after collection. The later readings deliberately force another collection and page release. Only this diagnostic adds them. Its CPU time includes the extra work.
- [CPU samples](trial/cpu.csv) · Run `-cpuprofile` on eight fresh three-turn processes per build. Combine profiles by build with `go tool pprof -top -cum`. Flat percentages are local to the function. Cumulative percentages include callees and overlap. The loopback server and benchmark driver are in the same process here. The memory scenario explicitly returns unused pages after opening the session. Its profile includes that work.
- [Read volume](trial/reads.csv) · Add `count-checkpoint.patch` to a disposable copy of uagent v0.10.0 and `count-codec.patch` to B. Repeat with three turns, then twelve, once each. Record the length passed to the process scan, committed bytes consumed by the decoder and length of the tail on close. The fixture has no compaction checkpoint. These are logical bytes. File caching can keep the storage device idle.
- [Store](trial/store.csv) · Add `store_test.go` as `retained_probe_test.go` in core's `harness/sessionstore/localfile`. Point `P12_SESSIONS` at a directory containing just the large synthetic log. Run `TestStoreRetentionProbe` with the store and resume result kept alive. Measure the live heap relative to opening the store, first after resume and then after paging all 4,913 items in batches of 256. The fixture has no pending operations. Each process reports the median of five loads. The separate `BenchmarkStoreRestoreProbe` requests all items in one page with `-test.benchmem -test.benchtime 10x`. The ordinary store comparison uses the default compiler settings.

### Request encoder experiment

[Alternative samples](trial/alternatives.csv) use the same diagnostic with three and twelve turns. Four groups each tested the earlier core (`a`, `1aad564`), reuse of record envelopes, a smaller append cache and shell decoding (`d`, `1eafa63`), then those three changes with encoder reuse (`e`, `1eaf4d8`). The rows retain their original group numbers from a five-way test. The omitted groups tried early versions of the replay buffers.

Compare `d` with `e` to isolate the encoder. Reusing the buffer saved 32 MiB over three turns and 29 MiB over twelve. After twelve turns, median idle footprint grew from 28.1 to 35.3 MiB. It was still 26.9 versus 34.2 MiB after forcing a collection and returning pages. The trial uses the original encoder.

## Recovery checks

The original kit included two extra test files. Run `interleave_test.go` inside core's `harness/sessionstore/localfile` and `p12_mixed_test.go` inside UAH's `internal/engine/embedded`. Use the race detector. Set `P11_RUNNER` and `P12_RUNNER` to the two standalone binaries.

The standalone writer persists the terminal operation before the tool status. The embedded writer can store the output in the status followed by a small marker. Cut each at its first durable copy, a partial next record and the end of that record. Resume with the other engine and then the original writer. Check both captured results byte for byte and check the file recording the two commands' side effects.

## Arena controls

Use core `1aad564` and the same store benchmark. Build all variants in this comparison with `GOEXPERIMENT=arenas`, including the ordinary Go controls. Run each in a fresh process four times per count. The macOS peak is the process high-water mark from `/usr/bin/time -l`. Bytes and object counts are Go benchmark results. Arena chunks serve more than one allocation, so compare peak memory and elapsed time as well.

```sh
GOEXPERIMENT=arenas GOWORK=off go test -mod=readonly -c -o "$BENCH" ./harness/sessionstore/localfile
P12_SESSIONS="$SESSIONS" /usr/bin/time -l "$BENCH" -test.run '^$' \
  -test.bench '^BenchmarkStoreRestoreProbe$' -test.benchmem -test.benchtime 10x
```

| Samples | Variants |
| --- | --- |
| [Ten restores](trial/arena.csv) | `base` untouched, `reuse1` ordinary envelope reuse, `reuse2` ordinary batches of 64, `realArena` one arena for the temporary record fields per restore |
| [One and 32 restores](trial/scale.csv) | Repeat with `-test.benchtime 1x` and `32x` to distinguish a single peak from repeated use |
| [Cleared references](trial/cleared.csv) | Repeat at 10 and 32 with ordinary reuse, `cleared` zeroing each record's fields before freeing the arena, and `bulk` doing the same with 64 records per arena allocation |

The two ordinary prototypes also reuse the fallback decoder. The selected build keeps that rare allocation on the error path. Each arena variant has its own matched ordinary control. Compare within the same series.
