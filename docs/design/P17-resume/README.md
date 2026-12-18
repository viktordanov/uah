# P17 · Opening a session

Use the existing run index for ID lookups. Keep the files authoritative. The local trial speeds up the path to the first screen without changing the saved session format, SQLite schema or checkpoint format.

1. [What improved](#what-improved)
2. [What still costs time](#what-still-costs-time)
3. [Storage experiments](#storage-experiments)
4. [Many workers](#many-workers)
5. [Repeat the checks](#repeat-the-checks)

## What improved

A virtual terminal compared `1eaf773b0` with the P17 implementation in `1eaf538a` on macOS arm64, Apple M4 Max, Go 1.27.5, four Go processors. The synthetic library held about 4,200 runs, 4,400 sidecars and 2,400 transcripts. It mixed chats, reviews, child sessions, converted histories and empty launches. Both programs opened the same two-run chat. [Twelve pairs](terminal.csv) alternated order on one populated index, with a new process per sample.

| Median | Before | P17 | Go allocation per operation |
| --- | ---: | ---: | ---: |
| Setup to first visible picker rows | 142 ms | 95 ms | 32.5 → 27.7 MiB |
| Enter to first transcript | 128 ms | 34 ms | 33.5 → 8.4 MiB |
| Direct ID to first transcript | 264 ms | 52 ms | 61.7 → 12.3 MiB |

Direct CPU time fell from 285 to 55 ms. After collection, live Go objects still occupied about 3.6 MiB in both direct runs. Allocated bytes include memory that was freed. The timings cover application setup, history lookup and painting in the [terminal harness](../../../tools/perf/README.md). They exclude executable startup, a physical terminal and network latency. A fixed model kept the provider out of these timings. System file caches were left alone.

- The picker reads local configuration. Model refresh, workspace instructions, hooks and engine construction wait for selection. A separate fake catalog with a 350 ms response added 355 ms to initial setup before the change. Picker setup took 0.2 ms and made no request afterward. Selection can still wait for the provider. The context meter and model menu use the chosen session's catalog.
- A literal ID or prefix narrows the run query before any sidecar reads. Matching filenames settle runless IDs and ambiguity. Exact IDs win. Opening the session checks the latest policy even when the listing had a usable sidecar.
- The picker avoids reading inherited histories of children it will hide. A listing resolves each workspace once. Two readers overlap metadata reads on large lists. In eight rounds opening four pickers at once, two readers finished in 156 ms using 1.02 CPU seconds across processes. Four took 185 ms and 1.76 CPU seconds. The original implementation took 191 ms and 0.77 CPU seconds. Two readers trade some CPU under contention for a shorter wait. These are simultaneous list operations including process startup, without rendering.
- Prompt recall decodes lines from the reader's buffer. For a 7.3 MiB synthetic history, allocation fell from 19.6 to 12.2 MiB. Long entries and an unterminated last entry still load.

## What still costs time

The [index](../../../internal/store/README.md) still checks summary size and modification time on every open. This catches changes from other UAH processes and the standalone runner. A warm open cost about 13 ms and a missing-index rebuild about half a second on both sides in six paired storage trials. Rebuilding the database leaves the files intact. Neither trial flushed the OS file cache.

On a different fixture with 1,900 hidden child histories without run records, listing fell from 685 to 63 ms with an early four-reader build. This measures sensitivity to the mix of files. It cannot establish why any particular installation stalls. Measure startup, opening the index, listing, resolving a selection, fetching models and reading the first page separately before attributing a multi-second delay to SQLite.

### Waiting for the picker

A detached 128 × 42 tmux pane showed the chat composer and “Opening the session” while the session list was still loading. The startup picker now accepts filter text and tab from its first frame. Enter needs a selectable row. Esc starts a fresh session and a late list cannot reopen the picker.

Four pairs of launches alternated the previous P17 preview (`1eaf4b83`) and a prototype of the picker changes on the same synthetic library. The timer ran from the first loading frame to the first visible rows. It excludes process startup and selection.

- On a populated index, median waits were 83 and 73 ms. Sampling and filesystem caches can move these short timings.
- With one changed summary and a second process holding a SQLite write transaction for two seconds, the median fell from 2.15 s to 360 ms. A full listing now falls back to the files when the writer stays busy. It still includes new and changed runs. ID lookups keep the longer timeout.
- A separate launch with the index removed took 1.45 s. The first open still rebuilds a missing index. Only the controlled lock test included a concurrent writer.

Two additional experiments used the synthetic library without the terminal. Skipping probes for absent transcripts saved 2 ms across 30 trials. Reading sidecars alongside the run index reduced a single warm listing from 81 to 60 ms across 16 pairs and the first listing on a fresh copy from 286 to 226 ms across four pairs. It added 2.9 MiB of allocation. Across eight rounds of four concurrent launches, median elapsed time changed from 157 to 155 ms while total CPU time rose from 1.03 to 1.24 seconds. Neither experiment is in the preview.

### Skipping unchanged hidden entries

The interactive picker in `1eafb9d73` caches only fingerprints of skipped entries. It still checks the run index, enumerates session names and reads each visible row. [Session lookup](../../../internal/session/README.md#files-and-history) explains how a first run, changed sidecar or newly imported transcript invalidates a hit. Deleting `cache/picker-v1` is safe. Direct IDs, `--last`, the policy check on selection and the SQLite schema are unchanged.

The same Apple M4 Max compared the previous preview `1eaf9d524` with this build. A synthetic library had 4,226 runs, 4,396 sidecars and 2,437 transcripts. The 109,472-byte cache held 3,421 fingerprints. All 992 interactive summaries matched the direct listing field for field, including after clearing, truncating or oversizing the cache. The test directory showed 465 chats and 510 reviews.

| Median wait from the first picker frame to visible rows in tmux | Previous | With cache support |
| --- | ---: | ---: |
| First open on a fresh copy, four pairs | 266 ms | 197 ms |
| Immediate reopen of each copy | 72 ms | 74 ms |
| Warm library, ten pairs | 72 ms | 63 ms |

Each launch used a new detached 128 × 42 pane and the same workspace. Pairs alternated order. Fresh APFS copies contained an existing SQLite index but no picker cache. The OS file cache was left alone. The fresh gain comes from using four readers while building the cache. Only one picker builds it at a time on a cold start. Other pickers continue with two readers. The gain depends on the number of hidden entries.

Separate process tests used ten alternating pairs per condition without terminal rendering. A warm listing took 74 → 54 ms and allocated 25.5 → 18.3 MiB. Touching a summary and one hidden sidecar before each listing took 78 → 58 ms. Four warm processes finished in 156 → 103 ms with 1.01 → 0.55 CPU seconds and 102 → 73 MiB allocated in total.

There is a cost to building the cache. With four simultaneous opens immediately after deletion, median elapsed time rose from 158 to 171 ms and total CPU time from 1.02 to 1.22 seconds. A library of 2,420 visible chats with nothing to skip took 55 → 57 ms. Keep these controls when comparing later changes.

## Storage experiments

Earlier storage probes used `9446c555` on the same machine. The run query through an open SQLite connection took 7.14 ms normally and 7.00 ms with a 256 MiB mapping limit. Six paired read-and-decode trials mapped immutable files one at a time. Sidecars took 65 → 92 ms, summaries 80 → 90 ms and requests 139 → 152 ms. A 32-file event sample took 6.2 → 6.3 ms. Mapping prompt history added little over borrowing the buffer. Keep bounded reads for mutable logs and the [recent page path](../../../internal/session/README.md#files-and-history).

A temporary table of sidecar metadata took 124 ms to populate once. Reading those columns and checking file size and time took 17 ms warm. This is a partial query. It excludes detecting new entries, processing changes, recovering deletions, merging runs and resolving imported transcripts. The smaller picker cache avoids copying display metadata into a second index. Policy, held content and tool grants stay in the original files. No migration or backfill is required for P17.

## Many workers

Four CLI workers with 10,002 records each used about 80 MiB combined on open, peaked at 500 MiB together, and settled at 124 MiB after a second prompt. These are macOS physical footprint samples, distinct from Go allocation counts. An idle virtual TUI showed no redraws over three seconds.

A long-history follow-up sent 16 KiB over a continuing WebSocket but allocated 130 MiB per worker. In separate Go profiles, about 39% of allocation passed through input encoding, 34% through log decoding and 17% through history reconstruction. Keeping the encoded cache across idle periods saved 50 MiB of allocation on that turn but kept another 22.5 MiB per idle worker. In three workers, using ordinary GC in place of immediate memory return raised idle footprint from 94 to 360 MiB. Keep eviction and memory return.

- The next experiment belongs in uah-core. Test whether a verified unchanged prefix can bypass encoding on a continuing connection. Require matching requests and full reconstruction on changed instructions, tools, rewinds, retries and reconnects. Measure allocation and retained memory separately.
- A valid compaction checkpoint cut five scripted answers from 841 to 294 ms in a separate long-history control. Synchronous repair delayed the first answer from 166 to 313 ms. P17 leaves checkpoint creation alone. Skipping an unusable fork plan after remote compaction cut preparation from 176 to 146 ms. Twelve independent child histories reopened with matching request hashes.
- Field ordering could save at most 39 KiB for 5,000 session summaries. Packing a transcript row saved 24 bytes, but 14 of 128 page shapes retained a larger array. Reserving rows helped some pages and hurt others. Neither experiment changed production types or serialization.

## Repeat the checks

These smaller regression benchmarks use generated sessions. The library benchmark separates picker listing and ID resolution for 2,000 runs. It excludes TUI paint time. Run the [concurrent process harness](../../../tools/perf/README.md#compare-concurrent-processes) for the worker controls.

```sh
go test ./internal/store -run '^$' -bench 'Benchmark(ResumeLibrary|RebuildIndex|LoadSession)$' -benchmem -count=5
go test ./internal/store -run 'TestResumeLiteralPrefix|TestPicker|TestRecentSummaryStatsRebuildAndFileFallback|TestReconcileRollsBack'
go test ./internal/tui/bubble -run 'TestStartupPicker'
go test ./internal/app ./internal/history ./internal/engine/embedded -run 'TestPickerWaitsForSelection|TestLoadKeepsOversize|TestCheckpointForkSummary'
```
