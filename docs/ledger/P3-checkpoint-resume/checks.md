# Checkpoint prototype · 12 December 2026

The three local branches are named `ledger/P3-checkpoint-resume`. Only the uah worktree points to the local uah-core and uagent libraries. Integration needs library releases from the owner.

## Recovery

The session log stays authoritative. A versioned sidecar identifies the log, the committed offset and sequence, a summary and the records needed after that summary. Reopening checks the file and hashes the prefix, then decodes the tail. A missing, stale or incomplete checkpoint falls back to the full log. Rewind invalidates the shortcut. Forks stage the files before publishing the child log.

The checksum still reads the covered bytes and the index grows with the record count. The prototype reduces parsing and allocation. It does not provide constant-time resume.

## First measurement

The first five-trial median fell from 164.19 to 29.66 ms and from 197.48 to 9.55 MiB allocated for the first post-compaction turn. The two synthetic fixtures both used the 10,000-record workload and covered 4,295 items. Their logs differed in size, 43,244,031 and 50,095,621 bytes. This was an early comparison before integrating other session work.

## Matched replay on `1eaf5aec`

Five alternating pairs used one 38,246,113-byte log with 10,002 records. Removing the 570,695-byte checkpoint forced full replay. Keeping it reduced the time from submit to first request from 150.11 to 23.76 ms and allocations from 145.70 to 9.94 MiB. A separate pair matched the captured request including all 224 input items.

Compared with the starting branch on independently recorded fixtures, three large streamed turns used 711.48 MiB of cumulative allocations instead of 1,276.04 MiB. Peak Go heap rose from 249.81 to 280.50 MiB. In three fresh-process pairs the median peak resident size rose from 334.41 to 340.55 MiB. Median settled size at 1.5 to 1.9 seconds after the last turn rose from 334.41 to 340.63 MiB. Sampling every 5 ms can miss short spikes.

## Library checks

The uah-core branch at `1eafa88` passed the build, uncached race suite, vet and changed-line lint on macOS and Linux targets. Full lint still reports the same 20 native and 19 Linux diagnostics as the unmodified `1eafb22b` with duplicate limits disabled. The uagent branch at `1eaf7fe` passed its build, uncached race suite, vet, both lints and Memoria. Linux lint is a cross-check from macOS.

**Open, default taken.** Keep the checkpoint disposable, leave all source logs intact and require a complete fallback. Keep local library replacements out of the integration branch.
