# Checkpoint resume · 13 December 2026

All three repositories use local branches named `ledger/P3-checkpoint-resume`. The uah worktree alone uses local module replacements. The owner needs to release both libraries before the integration branch can use this work.

## Recovery

The session log stays authoritative. A versioned checkpoint records the log identity, committed offset and sequence, a summary and the records needed after that summary. Reopening verifies the covered bytes and decodes the tail. A missing, stale, unreadable or incomplete checkpoint forces full replay. Rewind invalidates the shortcut. Hashing the prefix still reads bytes proportional to the log size. The index grows with the record count, so resume still depends on the length of the session.

A fork stages its files before publishing the child log. Recovery reconciles interrupted publication under the directory lock. A fork that requires the original tool ledger keeps its full log. The runner saves tool requests before running hooks and saves initial operation statuses before dispatch. A recovered command with uncertain effects stays unknown. The interruption fixture ran the command once instead of twice across checkpoint recovery, a torn checkpoint and rewind.

## Matched replay on `1eafc6cc`

Five alternating pairs used one synthetic 43,554,895-byte session (10,002 records, 666,972-byte checkpoint). For each pair, the probe restored the same history and summary. Hiding the checkpoint forced full replay. A separate pair matched the captured first request, including 226 input items. The digest starts with `2cdcebe45277`.

| Median | Full replay | Checkpoint |
|---|---:|---:|
| Submit to first request | 237.87 ms | 43.60 ms |
| First-turn allocations | 194.66 MiB | 11.28 MiB |
| Next submit to request | 240.25 ms | 42.99 ms |
| Next-turn allocations | 194.20 MiB | 10.83 MiB |

A second five-pair run with the same binary on a fresh 40,286,596-byte log measured 216.70 → 41.33 ms and 191.27 → 11.30 MiB. The 226 input items matched again. Both runs beat the 50 MiB allocation target and missed the 40 ms timing target.

## Uncompacted sessions

All three streamed requests on the same 43,265,744-byte uncompacted log matched the integration branch byte for byte after decompression. The performance harness ran 22 scenarios three times on macOS arm64 with a scripted provider. The comparison below uses independently recorded fixtures on the starting branch and the checkpoint branch. The three-turn histories were 41.21 and 34.74 MiB. The 34.9% drop in allocations exceeded the 30% target.

| Metric | Baseline | Checkpoint branch | Change |
|---|---:|---:|---:|
| Three large streamed turns, CPU · allocated | 991.83 ms · 1,276.05 MiB | 780.44 ms · 830.35 MiB | −21.3% · −34.9% |
| Same turns, peak heap · retained | 249.81 · 105.84 MiB | 234.89 · 56.73 MiB | −6.0% · −46.4% |
| Separate run, peak · settled RSS | 338.53 · 338.53 MiB | 312.03 · 312.06 MiB | −7.8% · −7.8% |

Three alternating fresh-process pairs measured 933.70 → 867.08 ms CPU and 1,290.02 → 852.12 MiB allocated. The median peak and settled resident sizes were 338.53 → 312.03 MiB and 338.53 → 312.06 MiB. These samples include the scripted provider. The monitor samples every 5 ms, so it can miss short spikes. Settled size is measured 1.5 to 1.9 seconds after the last turn. CPU measurements depend on the fixture and the load on the machine.

Some uncompacted operations took longer. Time to the first request rose from 217.52 to 292.25 ms, a workload turn from 510.81 to 676.53 ms and a fork from 449.81 to 673.78 ms. The two versions recorded their own logs and the workload turn performed 22 and 28 syncs respectively. This comparison cannot isolate the cost of the checkpoint changes.

## Integration and recovery checks

The integration in `1eaf4a13` combines prepared context, history paging and managed caches. The focused run passed 213 tests across 11 packages before a function split. The 51 checkpoint tests passed after the split. Full and checkpoint replay agreed on live and interrupted clears, goal skills, resource mentions, replay of late tool results, rule changes and startup instructions. Changing the enabled MCP names forces a fresh replay.

The final review caught a rollback that could remove a visible child's summary. Three cases reproduced the defect. On `1eafc6cc`, rollback stops when the log cannot be removed or verified. All 15 focused fork tests passed. A child kept the full 157,333-byte log if a failed command needed its original evidence. With zero or one tool call retained, the projected logs used 1,377 and 5,876 bytes respectively, with matching requests.

The branch passed a build, uncached race tests in 57 packages, native and Linux-targeted lint, Memoria, merge simulations and compiled probes. The experiment still requires local modules.

## Earlier measurements

### First measurement

The first five-trial median fell from 164.19 to 29.66 ms and from 197.48 to 9.55 MiB allocated for the first post-compaction turn. The two synthetic fixtures both used the 10,000-record workload and covered 4,295 items. Their logs differed in size, 43,244,031 and 50,095,621 bytes. This was an early comparison before integrating other session work.

### Matched replay on `1eaf5aec`

Five alternating pairs used one 38,246,113-byte log with 10,002 records. Removing the 570,695-byte checkpoint forced full replay. Keeping it reduced the time from submit to first request from 150.11 to 23.76 ms and allocations from 145.70 to 9.94 MiB. A separate pair matched the captured request including all 224 input items.

Compared with the starting branch on independently recorded fixtures, three large streamed turns used 711.48 MiB of cumulative allocations instead of 1,276.04 MiB. Peak Go heap rose from 249.81 to 280.50 MiB. In three fresh-process pairs the median peak resident size rose from 334.41 to 340.55 MiB. Median settled size at 1.5 to 1.9 seconds after the last turn rose from 334.41 to 340.63 MiB. Sampling every 5 ms can miss short spikes.

On `1eaf61a3` another five alternating pairs used a 39,511,292-byte session with 10,002 records. Median first-request time fell from 167.59 to 30.11 ms and allocations from 146.77 to 10.00 MiB. The next request took 162.40 and 32.55 ms. All 224 input items matched in a separate pair.

## Library checks

The uah-core branch at `1eaf140` passed the build, uncached race suite, vet and changed-line lint on macOS and Linux targets. Full lint still reports the same 20 native and 19 Linux diagnostics as the unmodified `1eafb22b` with duplicate limits disabled. The uagent branch at `1eaf7fe` passed its build, uncached race suite, vet, both lints and Memoria. Linux lint is a cross-check from macOS.

**Open, default taken.** Keep the checkpoint disposable, leave source logs intact and require full replay as a fallback. Once the owner releases the libraries, pin the released versions, remove the two local paths and rerun the replay and integration checks before merging.
