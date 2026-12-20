# P12 · Allocation pressure during resume

[Integration checks](../192-runtime-integration/release-checks.md) · [Methods and samples](method.md) · [Previous trial](../P11-many-instances/README.md)

**Keep the simpler Go changes.** Sixteen workers with 10,002 records each used 314 MiB less at the first peak and 227 MiB less at the second. Each worker allocated 12.6% fewer bytes and made 7.6% fewer allocations. CPU time and idle memory changed little.

1. [Try it](#try-it)
2. [What the trial saves](#what-the-trial-saves)
3. [What changed in core](#what-changed-in-core)
4. [What the alternatives cost](#what-the-alternatives-cost)
5. [Where to look next](#where-to-look-next)

## Try it

The original demo was temporary. Use the [concurrent process test](../../../tools/perf/README.md#compare-concurrent-processes) for a matched comparison and the [offline checks](../192-runtime-integration/README.md#repeat-the-offline-checks) to verify background compaction and a headless goal.

The two `ledger/P12-allocations` branches started from P11. UAH used the same application code at `76f554c8`. Only uah-core changed at runtime, from `1aad564` to `1eafdc1`. The selected core revision shipped in v0.13.0. The [integration record](../192-runtime-integration/README.md#revisions-and-checks) shows where the branches fit.

## What the trial saves

The [two-prompt test](trial/lean-workers.csv) compares four groups per build and reports medians. Allocated bytes and counts are per worker across its lifetime, including memory it later frees. Peak and idle are the combined macOS physical footprint. CPU sums the workers' user and system time.

| Workers × records | Allocated MiB per worker | Allocations per worker | Second peak MiB | Idle MiB after turn two | Total CPU seconds |
| --- | ---: | ---: | ---: | ---: | ---: |
| 16 × 108 | 20.0 → 19.6 | 141,907 → 141,669 | 325.2 → 321.3 | 307.5 → 308.7 | 2.23 → 2.27 |
| 8 × 1,995 | 80.7 → 72.2 | 220,150 → 212,059 | 348.0 → 313.1 | 193.6 → 192.5 | 1.75 → 1.80 |
| 16 × 10,002 | 339.5 → 296.8 | 550,824 → 509,092 | 1,969.9 → 1,742.6 | 412.1 → 405.1 | 10.15 → 10.00 |

The 16 long-history workers answered the second prompt in 463 ms versus 467 ms. Medium histories used about 10% fewer bytes at the second peak, while CPU rose 2.7%. Small histories saw little change in memory and replies took 4 to 7 ms longer. The model was scripted locally. The timings give little evidence of a speedup.

Over [twelve streamed turns](trial/lean-turns.csv), cumulative allocation fell from 1,330 to 1,075 MiB, a 19.2% reduction. The embedded process settled at 28.3 MiB versus 26.9 MiB. Live Go objects accounted for about 4.8 MiB in both builds.

The [standalone store](trial/lean-store.csv) restored 4,913 items with no pending operations. It made 77,774 allocations per restore, down from 97,804. Elapsed time was 39.8 versus 40.2 ms. After paging all items, the store and resume result held 0.42 MiB above the opening heap, down from 10.92 MiB. A session with pending work still needs that work's payloads.

## What changed in core

- `1eaff250` reuses the outer log record while decoding. Each line keeps its own data.
- `1eaf4c9` keeps an operation's ID, position, type and version in the append cache. The history and recovery state own the actual payloads.
- `1eafa63` uses up to 64 KiB of stack space to unescape recorded shell output. Small and oversized states keep the usual decoder.
- `1eaff0b` returns an error for a JSON `null` item in the session and model decoders. Fuzzing exposed a crash on this input in the previous build.

[Recovery checks](method.md#recovery-checks) covered 12 combinations of runner version, write order and interruption point. Two large command results survived two restarts without a repeated side effect. The log format, public API and provider protocol are unchanged.

## What the alternatives cost

**Experimental arenas.** An [arena for temporary record fields](method.md#arena-controls) peaked at 306 MiB over 32 restores. Clearing pointers before freeing it brought that down to 117 MiB. Batching and clearing reached 111 MiB. Ordinary Go reuse peaked at 92 MiB. The best arena version counted fewer allocations but used about the same bytes per restore and saved less than a millisecond. The trial needs no experimental compiler flags.

**Request encoder reuse.** The [encoder experiment](method.md#request-encoder-experiment) saved about 30 MiB across a run whether it lasted three or twelve turns. It added about 7 MiB at idle after twelve turns. The trial keeps the existing encoder.

**Sharing duplicate output.** Core `1eaf107` reused storage when a terminal operation and its history item held identical bytes. That saved [18.5% of allocated bytes](trial/workers.csv) against P11. An [eight-turn comparison](trial/crowd.csv) exposed an idle cost after two quick prompts. The [direct comparison](trial/pair.csv) below keeps 16 long-history workers and changes only that reuse. Each pause lasts 1.8 seconds.

| Group footprint in MiB | Peak | Turn 1 idle | Turn 2 idle | Turn 4 idle | Turn 8 idle |
| --- | ---: | ---: | ---: | ---: | ---: |
| Shared output | 2,032 | 408 | 404 | 505 | 412 |
| Independent output · selected | 2,093 | 399 | 392 | 407 | 408 |

The selected version traded 61 MiB at peak for 99 MiB less after turn four. The difference narrowed by turn eight. The [two-worker diagnostic](trial/four-heap.csv) showed similar live heap sizes even when macOS charged the processes different amounts. The cause of the difference remains uncertain. Core `1eafdc1` removes the sharing logic and keeps its interruption test.

## Where to look next

The [CPU samples](trial/cpu.csv) from the shared-output experiment show less time clearing memory and more time copying bytes. In the [twelve-turn diagnostic](trial/reads.csv), the process recovery scan read 460 MiB and the core decoder read the same 460 MiB. Closing each run needed only the appended tail. Those figures measure logical reads through the file cache.

The next experiment should test whether one validated pass can supply both recovery and replay on an uncompacted session. It must preserve the session lock, handle a changed or torn log and keep the idle heap bounded. Caching full decoded histories between turns would cost memory in every idle worker.
