# P18 · Concurrent turns and history costs

[Ledger](../LEDGER.md#p18--concurrent-turns-and-history-costs) · [Session loading study](../../design/P17-resume/README.md) · [Compare concurrent processes](../../../tools/perf/README.md#compare-concurrent-processes)

1. [Worker comparison](#worker-comparison)
2. [Picker and SQLite](#picker-and-sqlite)
3. [History replay](#history-replay)
4. [Idle and active requests](#idle-and-active-requests)

## Worker comparison

The worker baseline uses UAH `1eafdfa0` with core v0.15.1 (`1eaffcab6`). The worker comparison uses a disposable module file to isolate the changes from the upgrade to v0.15.1 on main. The picker comparison holds the earlier v0.14.0 pin constant. The integration checks also cover the newer pin at `1eaf435c`.

The workload starts independent `uah exec --stdin` processes, each with a fresh copy of the same history and a local model. It sends a prompt to all workers, allows two seconds at idle, sends a follow-up on each open WebSocket and waits again. Each worker has two Go scheduler threads available. The comparison checks the request digest on each turn for each worker. The time for a turn ends at the last answer.

The [performance guide](../../../tools/perf/README.md#compare-concurrent-processes) gives the commands and units. Run both sides on a quiet machine. Compare medians of four groups per build. A single pair is a smoke test. Use the same binary on both sides first to estimate run-to-run variation.

### Control

On 18 December 2026, eight workers with 1,995 records each on an Apple M4 Max running Go 1.27.5 gave these results with the same binary on both sides.

| Group metric | First set | Second set |
| --- | ---: | ---: |
| Total CLI CPU | 1,566 ms | 1,601 ms |
| First turn | 247 ms | 261 ms |
| Follow-up | 159 ms | 166 ms |
| Sampled peak during follow-up | 313 MiB | 309 MiB |
| Final idle footprint | 205 MiB | 209 MiB |

The samples exclude the model server and benchmark driver. A 10 ms sampler can miss short spikes. Idle footprint measures memory charged to the processes. Allocation figures measure cumulative bytes allocated during the operation, including memory already freed.

## Picker and SQLite

On generated data with 4,226 runs, the startup picker was timed in separate detached tmux servers. Both binaries include the [P17 picker cache](../../design/P17-resume/README.md#skipping-unchanged-hidden-entries). The first frame accepts a filter. The wait ends when session rows appear. No chat was selected. Each pair alternates which build runs first.

| Time after the first frame | Pairs | Original | Batched |
| --- | ---: | ---: | ---: |
| Unchanged library | 6 | 68 ms | 65 ms |
| 100 summaries with new timestamps | 6 | 382 ms | 65 ms |
| Missing database | 4 | 363 ms | 293 ms |

The full-text table has no index on run ID. Deleting its rows separately for each run repeated the same scan. [The store](../../../internal/store/README.md#how-it-works) now groups deletes and reuses statements after securing the write lock. Preparing them earlier broke the normal wait for a competing writer. The lock test covers that failure. No schema or file format changed.

A separate store benchmark used eight alternating pairs, 4,226 summaries and 2,420 sessions. The table shows medians for opening and closing the index. Forget measures only the transaction. The terminal trial used smaller records, so the two sets of timings measure different workloads.

| Store operation | Original | Batched |
| --- | ---: | ---: |
| Fresh rebuild | 609 ms | 472 ms |
| Unchanged | 19.4 ms | 20.1 ms |
| One new timestamp | 26.4 ms | 25.1 ms |
| 100 rewritten prompts and answers | 398 ms | 35 ms |
| 100 removed runs | 368 ms | 27 ms |
| Forget 100 sessions | 348 ms | 7.4 ms |

Four simultaneous readers saw all 260 updated runs while a writer held the lock. Median time for all four to finish rose from 159 to 173 ms over four trials. Recovery after release took 14 and 12 ms respectively. The file fallback stays available.

The unchanged path still checks every summary. System calls accounted for 86.6% of CPU samples over 100 warm opens. Reusing scan destinations saved 132 KiB per open with no clear CPU gain. The run stamp already occupies 16 bytes for two 64-bit values. The trial keeps the existing layout and Go allocator. The profile did not identify a loop worth moving to Rust.

```sh
go test ./internal/store -run '^$' -bench 'Benchmark(RebuildIndex|ReconcileChanges|ResumeLibrary)' -benchmem -count=5
```

## History replay

Core `1eaf690` validates operation updates without copying their recovery data when an uncached history read, inspection, fork or append only needs the history. Full resume and checkpoint recovery still decode it. Six alternating pairs of five operations on a 10,002-record fixture produced the same 4,906 history items.

| Allocated bytes per operation | Original | Trial |
| --- | ---: | ---: |
| Uncached history | 48.6 MiB | 32.8 MiB |
| Inspect | 48.3 MiB | 32.5 MiB |
| Fork | 54.2 MiB | 38.5 MiB |
| Full resume and cached history | 48.6 MiB | 48.6 MiB |

Fork time rose about 2%. Uncached reads made about 0.5% more allocations by count. The benefit is fewer bytes allocated. A standalone fixture with 645 pending results used 54% fewer bytes to read its history. A fixture without tools stayed flat.

## Idle and active requests

A successful WebSocket continuation can reuse a verified prefix. It checks the source items, tool types, request fields, previous output and wire digest. A changed input, reconnect or expired response ID can still require the complete request. The idle cache drops the encoded input. The first request after idle can reuse its frozen reasoning bytes in the normal bounded cache until the next idle period.

The first prototype repeatedly froze the input after a single idle period and used 343 MiB over 64 calls. The follow-up experiment limited the shortcut to one request after idle, then reused the canonical reasoning bytes. Always test consecutive calls as well as a single follow-up.
