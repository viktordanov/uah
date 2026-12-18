# P19 · Filesystem checks and session queries

[Ledger](../LEDGER.md#p19--filesystem-checks-and-session-queries) · [Session index](../../../internal/store/README.md) · [Medians](medians.csv)

On every open, uah still checks every run summary. Another process can rewrite a summary in place without touching either directory timestamp. A shortcut based on those timestamps could show old runs and search results.

1. [What changed](#what-changed)
2. [Measurements](#measurements)
3. [Alternatives and checks](#alternatives-and-checks)
4. [Compared with v1.24.0](#compared-with-v1240)

## What changed

- The scan opens `runs/` once, checks summary size and modification time relative to that directory, and sorts only changed runs. An unchanged scan skips the transaction. A warm open allocated 2.99 → 1.47 MiB on the ordinary fixture. These are cumulative Go allocations.
- SQLite reads `run_id`, `summary_mtime` and `summary_size` from the new `runs_by_stamp` index. Previously this scan read table pages containing prompts. The first open adds the index to version 3 in place. The ordinary 4,226-run database grew by 128 KiB.
- Listing, literal prefixes and full-text results now follow `runs_by_session` in ascending start order. SQLite's query plan no longer includes a temporary sort. Folding preserves the oldest prompt, latest settings, token totals and end time. The UI still shows the most recently active session first.

## Measurements

On 18 December 2026, UAH `1eaf515f` and `1eafd60b` ran on the same Apple M4 Max with Go 1.27.5, four Go processors per process and core v0.15.1. Generated files stayed in place. Each build used a separate copy of the same starting database. Each single-process result is the median of six alternating pairs. Each sample averages four calls after one warm-up. The OS file cache stayed warm.

The ordinary (`med`) and long-prompt (`long`) libraries each contain 4,226 runs in 2,420 sessions. The prompts contain about 160 bytes and 9 KiB respectively. The picker returned 975 visible rows. Each time in the table measures one operation. Picker times include reconciliation and sidecar reads and exclude terminal rendering and provider startup.

| Operation | Ordinary, ms | Long prompts, ms |
| --- | ---: | ---: |
| Read indexed stamps | 1.80 → 1.15 | 9.85 → 1.15 |
| Open, reconcile and close | 13.90 → 11.97 | 22.35 → 11.83 |
| Read and group all run rows | 8.39 → 6.37 | 23.88 → 18.59 |
| Look up a session ID including open | 13.77 → 11.99 | 22.39 → 12.23 |
| Load the picker | 44.39 → 40.58 | 73.65 → 59.19 |
| Load the picker with four concurrent processes | 82.77 → 79.62 | 145.39 → 118.31 |

The four-process row is the median per process across 16 ordinary pairs and four long-prompt pairs. The first four ordinary pairs were slower (76 → 80 ms). The next 12 were faster (83 → 78 ms). The ordinary concurrency result is small compared with the variation.

The other controls were 4,200 runs in 100 sessions (`dense`) and 24 runs in 12 sessions (`tiny`). Their picker times were 23.92 → 20.62 ms and 0.73 → 0.73 ms. Digests of grouped rows, picker rows, ID lookup, search, tokens and activity matched across both builds for all four libraries.

A separate write fixture used 4,226 runs with larger requests over four alternating pairs. Replacing 100 runs took 29.7 → 26.9 ms. Rebuilding an absent database took 349 → 359 ms and forgetting 100 sessions took 6.7 → 7.1 ms. The latter measures just the transaction. The new index adds some work on writes.

## Alternatives and checks

A separate index on `started_ns` saved about 0.13 ms on activity and changed token listing from 6.03 → 5.22 ms on the ordinary fixture and 14.27 → 14.51 ms on long prompts. The trial omits it. A targeted session query already took around 0.05 ms on an open connection. Most of the wait came from opening and reconciling the library.

Run these checks locally on the application branch. The smaller benchmarks use 2,000 generated runs. Compare with the same test files on the baseline. The upgrade test recreates the index on a version 3 database and changes a summary while preserving its size and both directory timestamps.

```sh
go test ./internal/store -run 'Test(StampIndexUpgradeAndRewrite|SessionListingTiedStarts|PickerListsChangedRunsWhileAnotherWriterHoldsIndex|Reconcile)'
go test ./internal/store -run '^$' -bench 'Benchmark(LongPrompts|ReconcileChanges|ResumeLibrary|RebuildIndex)$' -benchmem -count=5
```

## Compared with v1.24.0

[Six alternating pairs](release-1.24.2.csv) compared v1.24.0 (core v0.14.0) with the application at `1eafd929` using core `1eaf1fa` (v0.15.2) through a temporary module override. Each pair used the same generated mix of 2,000 runs, 200 sessions with runs and 700 sidecars. The 192 visible session IDs, their order and run counts matched on every run. Direct lookup found the same ten-run session.

| Warm operation | v1.24.0 | New build | Go allocation per operation |
| --- | ---: | ---: | ---: |
| Load the picker | 19.66 ms | 10.40 ms | 6.25 → 3.14 MiB |
| Find a session by ID | 18.65 ms | 3.60 ms | 5.76 → 0.72 MiB |

These are medians on an Apple M4 Max running Go 1.27.5 with four Go processors. The timer excludes process startup, painting the terminal and opening the selected transcript. The smaller fixture and the baseline differ from the storage trial above.

To repeat, use the [BenchmarkResumeLibrary fixture](../../../internal/store/resume_test.go) with `-benchtime=8x -benchmem` once per build per pair. For v1.24.0 copy only the benchmark and its imports. Replace both calls to `store.Picker` with that tag’s [picker callback](https://github.com/viktordanov/uah/blob/v1.24.0/cmd/uah/tui.go#L176-L183) sequence of `store.List`, `session.WithHistory` and `session.Interactive`. On each side warm both the picker and `app.FindSession` with `sessionID(100)` before timing. Each sample uses a fresh test process and fixture.
