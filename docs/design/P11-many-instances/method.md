# Repeating P11

[Interpretation](README.md) · [Local builds](../../ledger/192-runtime-integration/handoff.md#rebuild-the-cli) · [Concurrent process test](../../../tools/perf/README.md#compare-concurrent-processes)

2026-12-17 · macOS arm64, Apple M4 Max, Go 1.27.5, `GOMAXPROCS=2` per process. One build or measurement group at a time. All inputs were generated locally. The model was scripted on loopback. Keep the fixture, environment and machine load as similar as possible. Compare the same binary twice to gauge noise.

## Compare the builds

| Build | UAH | uah-core | uagent |
| --- | --- | --- | --- |
| A · [release comparison](trial/release.csv) | v1.23.3 at `1eaf6ca2` | v0.12.0 | v0.10.0 |
| A · initial local trial | `1eafff50` | `1eafc93` | v0.10.0 |
| B · updated local trial | `44636c25` | `1aad564` | v0.10.0 |

For the release control, build the existing tag using `GOWORK=off` and its unchanged module pins. Build each preview with its matching local core. Use the same compiler and flags, giving each binary its own development or release version label. Set `BEFORE` and `AFTER` to the absolute binary paths. From the updated UAH checkout run the same driver for both. Use a disposable workspace for each pair and select the new pair's Go workspace for this command.

```sh
for size in small medium large
do
  case "$size" in
    small)  n=16 ;;
    medium) n=8 ;;
    large)  n=4 ;;
  esac
  go test -mod=readonly -count=1 -v -timeout=9m \
    -run '^TestConcurrentInstances$' ./tools/perf/perf \
    -args -instances-before "$BEFORE" -instances-after "$AFTER" \
    -instances "$n" -instances-size "$size"
done
```

For the extra 16-worker release comparison, repeat the large case with `-instances 16 -instances-size large` on a machine with several GiB of spare memory and disk space.

- [Two turns](trial/instances.csv) · Four groups per build in BAAB ABBA order. All workers get distinct copies of one session, one prompt at a time. Each process must print both exact replies and exit cleanly. The driver checks total request count and the sorted list of request sizes across groups. Equal lengths alone cannot establish equal content.
- `OpenMiB` is a group reading one second after launch. `IdleMiB` and `FinalMiB` are two seconds after all replies on each turn. The peak columns sample every 10 ms and can miss shorter spikes. macOS reports summed physical footprint. Linux uses summed RSS, which can count shared pages more than once. `CPUMS` sums user and system time of the CLIs through exit. It excludes the parent test and model.
- [Burst](trial/burst.csv) · A separate driver sent the next prompt as soon as all eight workers replied, for eight rounds on medium histories. `total` sums the eight group response times in ms. `later` is the median of rounds 2–8. `active` samples MiB at the last answer and `final` two seconds later. B used the local dependency trial that became `1eaf945d`. All 64 replies, lengths and exits were checked per group. The driver uses its own fixed fixture and a streaming HTTP responder.

### Sustained workers

[Steady state](trial/steady.csv) uses the release and updated CLI, a single medium seed, eight workers and 32 prompts each. Reuse each worker's path across groups, replacing its disposable files with a fresh seed. A scripted HTTP server gives each turn a stable response ID. Compare the sorted list of (length, SHA-256 of request body) pairs against group one. The table shows one digest over the concatenated body hashes in that sorted order for each group. All 2,048 replies and process exits were checked.

The driver in the local trial at `evidence/P11/probes/steady.py` sends the next prompt as soon as the last answer arrives. At turns 1, 16 and 32 it pauses for two seconds to measure idle memory. It then samples the group again after one, one and five more seconds respectively. `idle_cpu_ms` is the group CPU spent during the final five seconds. `total_ms` adds elapsed group response times across turns and excludes these pauses. `cpu_ms` includes launch, all turns, idle waits and shutdown. Sampled peaks exclude the loopback server and driver. This driver hashes while streaming, so compare timings within this experiment only.

## Isolate each change

[Control groups](trial/controls.csv) use the same two-turn protocol. Compare within each named batch. Different batches can generate slightly different fixtures.

| Batch | Before → after | What it isolates |
| --- | --- | --- |
| `many-small`, `many-medium`, `many-med-retry`, `many-large` | First preview → `1eaf7c9b` with core `1eaff79` | Run lifetime, context snapshots, socket cleanup and the session reader before the owner’s v1.23.3 work |
| `control-medium` | `1eaf7c9b` twice | Measurement spread |
| `light-medium` | Same pair as `many-medium` | Updated test server on both sides |
| `aligned-large` | First preview → `f4f5f5a6` | Includes the v1.23.3 alignment from `626afc5c` |
| `width-small` | `f4f5f5a6` → its dependency change at `1eaf945d` | Upgrade only `go-runewidth` from v0.0.27 to v0.0.30 |

The two medium runs using the original server each cost about 7–8% more CPU with the new memory ownership. A GC trace showed one more collection on turn two, with too little extra CPU to explain the difference. The same builds with the streaming server used 4% less CPU for the candidate in a further comparison. The final candidate also changed startup. No single cause was established.

[Startup](trial/startup.csv) uses the width-only pair. Warm each binary once, then run BAAB ABBA six times for each command. A and B have identical version strings and must print identical output. `tool` runs `uah tool --help`, `version` runs `uah --version`. Wall time includes process creation. The [terminal test](trial/terminal.csv) uses `tools/perf -run '^tui/(small|large)$' -count 1` in eight fresh launches. TUI time starts inside the application. Widths matched from U+0000 through U+10FFFF with both East Asian and strict emoji options on and off, along with a multilingual wrapping, clipping and truncation sample under both ANSI methods.

## Separate process cost from Go heap

[Embedded measurements](trial/embedded.csv) compare `1eafa82a` and `43fe09e7`, which bracket the runtime changes before v1.23.3 alignment. Follow the [fixed template procedure](../../ledger/192-runtime-integration/trial/method.md#controls-with-the-same-recorded-inputs). Measure `load` for all sizes and run each `memory/<size>` separately with `-count 1`. Each A/B pair uses identical server code. Compare allocation numbers only within a pair.

The memory case collects before three streamed turns, waits two seconds, then measures retained heap and footprint. It collects again for the live heap. Values are deltas above the open session. A combined pilot gave a negative delta on the smallest history after a large load. The table uses fresh processes for every memory observation so earlier cleanup cannot affect it. In raw JSON, `commit` names the working directory when the probe ran. Use the build identities here and the binary metadata in the trial folder to identify the code under test.

[Server control](trial/harness.csv) compares `626afc5c` with just the `1eaf53e0` change on the same large memory case. Streaming plain HTTP bodies to `io.Discard` cut measured allocations from 518.4 to 376.3 MiB. Both retained 0.69 MiB extra live heap. This removes overhead inside the measurement process. It saves no bytes in the CLI itself.

## Reader and socket controls

- [Reader](trial/reader.csv) · `BenchmarkPriorNote` ran through `hasNote` and `sessionfile.ReadFrom` before and after `1eaf7c9b`. The 36,306,176-byte log has no note. The early-hit case inserts an external note after the header. Each observation uses `-benchtime=280ms -benchmem`. `FuzzItem` also checked 685,198 cases against the by-type decoder.
- [WebSocket](trial/socket.csv) · Core `1eafc93` → `1eaff79`. Eight observations per size and build. Send a long input, append three times and clear the shared input cache. Release the idle input where supported, measure live heap after GC, continue with an identical prefix, clear and release again. Require four incremental follow-ups. `append_us` averages the three active appends. Durations are whole microseconds, so zero can mean less than a microsecond.

## Rust probe

[Scanner](trial/scanner.csv) · Go 1.27.5 with `encoding/json/v2` and a Rust 1.98.0 nightly release build with `serde_json` 1.0.157 and `memchr` 2.8.4 read the same uncompressed bytes already in memory. All four samples per language agreed on rows, items, sequence sum, external inputs and decoded external text bytes. Each sample averages 12 full passes or 20,000 stops at the first external input. `ns` is nanoseconds per pass. The probe excludes file I/O, integration overhead, full operation decoding and malformed-history compatibility.

The trial folder's `evidence/P11` keeps the raw logs and disposable probe sources separately from the product. The reusable process comparison lives in [tools/perf](../../../tools/perf/perf/instances_internal_test.go).
