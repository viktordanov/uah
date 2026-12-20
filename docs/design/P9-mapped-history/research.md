# P9 · Memory-mapped history

Researched at `1eafec5ec559120f715052573ea12bb20c3eae14` on 2026-12-16 for [P9](../192-runtime-integration/results.md#history).

The [implementation and measurements](README.md) followed this study. Memory mapping was an experiment.

## Summary

Borrowing records from a 64 KiB buffer halved the allocation volume of a full replay. Mapping each completed run was about as fast and kept the same amount of Go heap. The bigger opportunity is to stop retaining every decoded page and make old rows cheap to revisit.

## Current state

The TUI requests pages of 32 runs (`internal/tui/bubble/pages.go:13,104`). A normal page reads run summaries and **per-run** `events.jsonl` files. The session JSONL also matters for imported history and the model's separate resume path. Saved rewinds use full replay (`internal/session/pages.go:116–174`). A shared 1 MiB page reader copies each record before decoding events and reconstructing patches, tool output and answers (`internal/session/patches.go:42–95`). The reducer prepares older pages separately then retains the combined items, keys and indexes. A search can request the whole history (`internal/tui/state/historypage.go:27,113–222`).

### Measured on macOS 27.3 arm64, Go 1.27.5, two processors

The performance harness repeated two scripted local turns into 10,002 session records (41,246,706 bytes). Its 197 run files contained 4,906 event lines (24,192,024 bytes, largest 42,929). Nine fresh processes per cell, rotating the order, same warm fixture. Medians below. First means 32 runs and 672 transcript items. Full means all seven pages and 4,122 items. The comparison includes replay through the state reducer, excluding run discovery, index queries, layout, rendering and provider resume. Each variant produced the same hash of every exported item for its span.

| Span | Input reader | ms | Allocated MiB | Allocations | Retained MiB | Peak RSS MiB | Minor faults |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| first | ReadBytes 1 MiB (current) | 12.78 | 9.01 | 24661 | 0.76 | 31.08 | 313 |
| first | ReadBytes 64 KiB | 12.95 | 8.04 | 24649 | 0.73 | 30.13 | 247 |
| first | ReadSlice 1 MiB | 11.96 | 4.89 | 23832 | 0.74 | 29.27 | 182 |
| first | ReadSlice 64 KiB | 12.00 | 4.00 | 23817 | 0.77 | 29.03 | 173 |
| first | mmap + 64 KiB reader | 12.85 | 4.00 | 23811 | 0.77 | 29.14 | 451 |
| full | ReadBytes 1 MiB (current) | 77.67 | 62.62 | 143158 | 4.40 | 43.19 | 1083 |
| full | ReadBytes 64 KiB | 78.89 | 56.01 | 143130 | 4.40 | 41.73 | 973 |
| full | ReadSlice 1 MiB | 75.17 | 37.52 | 138061 | 4.40 | 43.11 | 1053 |
| full | ReadSlice 64 KiB | 74.20 | 30.92 | 138054 | 4.41 | 40.84 | 913 |
| full | mmap + 64 KiB reader | 73.92 | 30.95 | 138039 | 4.43 | 40.73 | 2502 |

Allocated is cumulative. Retained is the change after GC with the state kept live. Peak RSS includes the process and resident mapped pages. Minor faults are measured over the replay. Median major faults were zero. There is no evidence for a meaningful speed difference between mapping and borrowing here. Neither makes decoding free. The first page still costs about 24,000 allocations.

### How cheap could seeking be?

A separate lower bound used a precomputed 309,319-byte file of keys, plain text, commands and row offsets. For 1,000 deterministic jumps of 48 rows each, reading offsets and bytes into a reusable buffer took **1.159 ms total**. Reading the same ranges from a read-only mapping took **0.302 ms total**. Both loops allocated zero heap bytes and produced the same CRC. This excludes building, opening and mapping the index, the initial buffer, rich output, wrapping, rendering and search. The mapped loop incurred 18 minor faults. Zero allocations here still costs resident memory.

## What must be done

1. Try `ReadSlice` with a 64 KiB reader in `internal/session/patches.go` and `pages.go`. Consume each borrowed line immediately. Copy only on overflow. Preserve the final unterminated record, cancellation on refill and records larger than 1 MiB. Check the decoders retain no aliases, including imported runs in `prior.go`.
2. Measure a **bounded** page cache in `internal/tui/state/historypage.go` and `internal/tui/bubble/pages.go`. Keep the viewport, one adjacent page in each direction and the mutable live tail. Track pinned prompts, scroll anchors, selection, expanded groups and search by stable keys. Stream searches through evicted pages. Compare heap after traversing 1× and 10× as many pages and after returning to the tail.
3. Only if repeated seeks dominate, prototype an advisory, versioned offset index over **immutable sealed data** in `internal/session`. Compare a reusable ReadAt buffer and windowed read-only mappings. Map only bounded regions, never let borrowed slices escape and unmap on eviction. Fail back to normal replay on unsupported platforms or invalid indexes. Never mmap a file that a concurrent trim or rewrite can truncate. A private mapping can still fault on truncation.
4. Keep raw logs authoritative. Invalidate by generation on append, compaction, import, rewind, fork or repair. Measure cold and warm opens, full search, rapid backscroll, first paint and redraw p50/p95 alongside disk cost, faults, RSS and allocations. Include huge single runs and image-heavy histories. No persistent cache for side conversations.

## Decisions for the owner

Start with borrowed lines and bounded decoded pages. Defer a separate display file until a real viewport benchmark shows that its latency benefit pays for duplication, maintenance and extra disk usage. The target is stable memory as a session grows, with allocation-free repeated lookups where possible.

## Verification

Run `python3 docs/design/P9-mapped-history/measure.py` from a checkout containing the baseline commit. It exports the baseline, applies the probe only there, compiles once and uses isolated homes and the local fake server. All files disappear with the temporary directory. The recorded run used an existing disposable export and the script's optional fixture-directory argument. The only mapped files were synthetic and immutable. No private sessions, provider calls or product changes. The single machine and warm workload do not establish cold-start or production latency.

## Size and risk

Small reader experiment, larger UI change. Page eviction can silently break search and jumps. Mapping mutable logs poses a process crash risk. Compare exact replay and screen contents before evaluating speed.
