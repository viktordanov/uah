# How to read the performance evidence

The target is many simultaneous uah sessions that stay cheap between turns and respond quickly under load. Start from the symptom. The [tools guide](../../tools/README.md) gives the commands. [Open P items](../ledger/LEDGER.md#open) own the work. This page records what the experiments established and where the numbers stop applying.

1. [Choose a comparison](#choose-a-comparison)
2. [Read the release results](#release-comparisons)
3. [Reconsider a tradeoff](#choices-the-measurements-settled)

## Choose a comparison

| User-visible cost | Path to measure | Control |
| --- | --- | --- |
| Startup or resume | [Picker and transcript](P17-resume/README.md) → [checkpoint or replay](state.md#checkpoint-resume) → [first painted answer](192-runtime-integration/results.md#first-visible-answer) | Separate opening, submitting and painting. Compare cold and warm runs with identical histories and account conditions. |
| Many sessions | [Whole processes](../../tools/perf/README.md#compare-concurrent-processes) and [frame costs](P16-scale/README.md) | Match request hashes and terminal size. Record group CPU, idle footprint, peak and last answer. Go allocation, live heap and process footprint answer different questions. |
| Repeated commands or saved cuts | [P20 paired runs](P20-baseline/README.md#run-it) | Use the same probe revision on both builds, alternating order with overlapping load. Shell startup files affect results. Measure plain and rewound history separately. |
| Core change | [Core benchmarks](https://github.com/viktordanov/uah-core/blob/main/CONTRIBUTING.md#measure-a-change) then [embedded checks](../../tools/perf/README.md#isolate-a-runtime-cost) | Hold uah fixed while changing core. Verify the standalone runner, then retest both through the released pin before claiming a product win. |
| Quality or cost per task | [Agent trials](agent-tuning.md), [compaction probes](compaction-quality/README.md) and [task definitions](../../tools/agentbench/README.md#tasks) | Match model, effort, tasks and repeats. Check pass rate, latency and tokens. A local stub cannot establish quality. |

## Release comparisons

Use the linked samples for inputs, revisions and limits. These results have different baselines and cannot be added.

- **v1.22.0, P3.** A [validated checkpoint](state.md#checkpoint-resume) cut median time to the first request from 213.78 to 40.93 ms on 10,002 records. Both paths sent 226 inputs. The owner accepted the miss against 40 ms.
- **v1.24.0, 192.** [Sixteen workers](192-runtime-integration/release-checks.md#final-comparison-with-v1233) with 10,002 records each used 1,648.6 → 411.3 MiB in total after two answers against v1.23.3. The final comparison includes the supervisor move and PRs #19–21. The [earlier trials](192-runtime-integration/README.md) isolate individual changes.
- **v1.24.2, P17–P19.** [Picker work](P17-resume/README.md) preceded [batched updates and core v0.15.2](P18-workers/README.md), then [summary checks and query ordering](P19-storage/README.md#compared-with-v1240). On a warm 2,000-run fixture the picker took 19.66 → 10.40 ms comparing v1.24.0 to `1eafd929` with a temporary core override. The [tagged release](../releases.md#release-v1242) used the public pin. Terminal startup has its own fixture.
- **v1.24.3, P20.** [Four paired rounds](P20-baseline/README.md#release-v1243-compared-with-the-baseline) compared `1eaf6ffe` to `1eaf969f` with core v0.16.0. Eight `/bin/sh` commands took 204.8 → 68.8 ms. A saved rewind still cost about 48 ms extra to first frame. The earlier three-round baseline ran under greater load.
- **v1.24.4, storage.** On a [growing synthetic context](199-usage-logs/legacy.md#new-writes), doubling turns from 64 to 128 grew the combined logs from 3.51 to 13.60 MB before the fix and from 165 to 325 kB after it. In a separate [historical cleanup trial](201-usage-prune/verification.md#measurements), explicit deletion reclaimed 371,902,186 bytes, then zero on retry.
- **v1.24.4, display.** The [two resume cases](204-group-notices/research.md#reproduce-the-check) fell from 14 and 22 rows to two each at 80 columns. These are row counts. The probe did not measure resume latency.

## Choices the measurements settled

- Keep bounded pages and borrowed reads. [P9](P9-mapped-history/research.md) found 30.92 MiB allocated for full buffered replay and 30.95 MiB for mapping. Truncating a mapped log risks a fault. [P19](P19-storage/README.md) still checks each summary because a writer can edit a file in place.
- Keep connections lazy. [P10](P10-resume-latency/research.md) proposed handshake experiments. The [paired result](192-runtime-integration/results.md#first-visible-answer) did not establish a warm-turn win. [P18](P18-workers/README.md#idle-and-active-requests) checks active bursts after idle so saved memory does not hide repeated work.
- Prefer simpler Go ownership. [P11](P11-many-instances/README.md) released completed runs. [P12](P12-allocations/README.md) retained bounded buffers after comparing arenas. [P13–P16](P16-scale/README.md) reduced repeated decoding and rendering. The [warm-open profile](P18-workers/README.md#picker-and-sqlite) was dominated by system calls. A Rust boundary or rearranging the 16-byte run stamp lacked a measured case.
- Preserve the [effects and durability rules](state.md#syncing-the-session-file). P4 measured command costs under the old policy. P20 changed the macOS tradeoff explicitly. The [recovery test](../../internal/engine/embedded/recovery_parity_test.go) checks the observable result across hosts.
