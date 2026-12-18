# uah v1.24.2 · release draft

- [x] Scope confirmed from v1.24.1 through `1eafd929` plus the cache lock fix, with published uah-core v0.15.2. The patch keeps the v1.24 artwork.
- [x] Changelog and measurements checked against the application, library and all three performance studies. The headline comparison uses v1.24.0.
- [ ] Candidate commit recorded. Preflight, build, tests, lint, Memoria and host archive passed.
- [ ] Publication approved. Main CI and documentation passed on that commit. Check agentbench if triggered.
- [ ] Tag and release body verified. All four archives and checksums verified.
- [ ] Homebrew tested and published. AUR built and staged. Record signing status separately.
- [ ] Ledger updated, draft links replaced, draft removed and scratch cleaned.

<!-- release-notes -->

## Sessions

- **Start filtering immediately.** Type or press Tab while `uah resume` loads. Enter opens a session once a row appears. Model refresh, workspace instructions, hooks and engine setup wait until you choose. If setup fails, uah now reports the error and restores the terminal.
- **Open a specific session faster.** `uah resume <id>` narrows the lookup before reading session files. A busy SQLite writer no longer holds up the full list for its entire timeout. The file fallback includes recently changed runs and breaks ties consistently with the index.
- **Read fewer files on repeated listings.** Large libraries cache fingerprints of hidden entries in `cache/picker-v1` under the state directory. You can delete this file at any time. Uah still checks every run summary for changes made by other processes. Uah adds the new SQLite index on first use.
- **Preview cache cleanup again without a false busy error.** `uah sessions prune --caches` explicitly releases its locks when it finishes, even if a process starting at the same time still holds a copy of the file descriptor. Overlapping cleanup operations still block each other.

## Transcript and approvals

- **Fold a finished run into one row.** Turn on **Fold finished runs** in `/config`, or set `fold_runs = true` under `[transcript]`. This option is off by default. Your messages, answers, warnings, errors and the final reply stay visible. Click to expand, search to reveal a match, or use Ctrl+T for the full transcript.
- **Spot a failed or declined call.** Red counts show failures and amber counts show denials. Approval decisions, background shell exits and compaction notices stay with their tool group. Expand it to see each event.
- **Auto follows the conversation the agent received.** Uah records which messages and answers you supplied. The reviewer treats summaries, goals, attached resources, agent reports and older messages without authorship information as context. It rebuilds its view if a clear, rewind or compaction changes the history.
- **Review inline Computer Use scripts.** Auto can assess Python and Node code written out in the command, just as it assesses a script file. The reviewer must deny code it cannot inspect. Per-app permissions still require your consent. [#22](https://github.com/viktordanov/uah/pull/22)

## Performance since v1.24.0

**Warm picker loading took 47% less time and finding a session by ID took 81% less time** in a direct comparison with v1.24.0. All 12 runs returned the same 192 visible session IDs in the same order, with matching run counts and the same selected session.

| Operation | v1.24.0 | v1.24.2 sources | Go bytes allocated per operation |
| --- | ---: | ---: | ---: |
| Load the picker | 19.66 ms | 10.40 ms | 6.25 → 3.14 MiB |
| Find a session by ID | 18.65 ms | 3.60 ms | 5.76 → 0.72 MiB |

[Six alternating pairs](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P19-storage/README.md#compared-with-v1240) used 2,000 generated runs and 700 session metadata files. Each sample averaged eight calls on a warm index. These times exclude process startup, terminal rendering and opening the transcript. The comparison used v1.24.0 with core v0.14.0 and `1eafd929` with core `1eaf1fa` ([v0.15.2](https://github.com/viktordanov/uah-core/releases/tag/v0.15.2)).

The studies below isolate individual changes on an Apple M4 Max running Go 1.27.5. Each uses its own baseline and synthetic fixtures. Compare within a row. The savings overlap. Go allocations count bytes allocated during the operation, including bytes already freed. Worker memory measures the combined physical footprint sampled on macOS.

<details>
<summary><strong>Opening sessions, prompt history and picker caching</strong></summary>

[Terminal study and samples](https://github.com/viktordanov/uah/blob/v1.24.2/docs/design/P17-resume/README.md) · 12 alternating pairs from `1eaf773b0` to `1eaf538a`, about 4,200 runs and 2,400 transcripts. The virtual terminal includes setup and painting, with a fixed model and no network wait.

| Operation | Median time | Go allocations |
| --- | ---: | ---: |
| Setup to first visible rows | 142 → 95 ms | 32.5 → 27.7 MiB |
| Enter to first transcript | 128 → 34 ms | 33.5 → 8.4 MiB |
| Direct ID to first transcript | 264 → 52 ms | 61.7 → 12.3 MiB |

- CPU time to open a transcript directly fell from 285 to 55 ms. Live Go objects after collection stayed near 3.6 MiB. A simulated 350 ms catalog response previously added 355 ms to setup. The new picker setup took 0.2 ms and made no request. Selection can still wait for the provider.
- Recalling a 7.3 MiB prompt history allocated 19.6 → 12.2 MiB. Skipping an unusable checkpoint after remote compaction cut fork preparation from 176 to 146 ms. All 12 child histories reopened with matching request hashes.
- Four simultaneous listings took 191 → 156 ms with two metadata readers. Total CPU rose from 0.77 to 1.02 seconds in this earlier trial.
- In detached tmux trials against `1eaf4b83`, a two-second writer lock with one changed summary took **2.15 s → 360 ms** from the first loading frame to visible rows. An ordinary populated index took 83 → 73 ms. A deleted index still needs a rebuild.

The [picker cache comparison](https://github.com/viktordanov/uah/blob/v1.24.2/docs/design/P17-resume/README.md#skipping-unchanged-hidden-entries) used `1eaf9d524` and `1eafb9d73` with 4,226 runs and 4,396 metadata files. The cache occupied 109,472 bytes.

| Workload | Median time | Other measurements |
| --- | ---: | --- |
| First tmux open on a fresh copy with a populated index | 266 → 197 ms | Four pairs |
| Immediate reopen | 72 → 74 ms | Same copies |
| Warm tmux open | 72 → 63 ms | Ten pairs |
| Warm listing without terminal rendering | 74 → 54 ms | 25.5 → 18.3 MiB allocated |
| One changed run and one changed hidden entry | 78 → 58 ms | Ten pairs |
| Four warm listings together | 156 → 103 ms | 1.01 → 0.55 CPU seconds and 102 → 73 MiB allocated |
| Four simultaneous opens after cache deletion | 158 → 171 ms | 1.02 → 1.22 CPU seconds |
| 2,420 visible chats with nothing to skip | 55 → 57 ms | No hidden entries |

</details>

<details>
<summary><strong>SQLite updates, filesystem checks and long prompts</strong></summary>

[Batching full-text updates](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P18-workers/README.md#picker-and-sqlite) · 4,226 runs before and after `1eaf9be2`. Both picker builds included the earlier picker cache and used core v0.14.0. The store benchmark used larger records.

| What changed | Earlier | Batched |
| --- | ---: | ---: |
| Picker, unchanged library | 68 ms | 65 ms |
| Picker, 100 changed timestamps | 382 ms | 65 ms |
| Picker, missing database | 363 ms | 293 ms |
| Rebuild the store | 609 ms | 472 ms |
| Open an unchanged store | 19.4 ms | 20.1 ms |
| Update one timestamp | 26.4 ms | 25.1 ms |
| Rewrite 100 prompts and answers | 398 ms | 35 ms |
| Remove 100 runs | 368 ms | 27 ms |
| Forget 100 sessions, transaction only | 348 ms | 7.4 ms |

Four readers found all 260 updated runs while a writer held the lock. The time for all four to finish rose from 159 to 173 ms. Once the writer released the lock, recovery took 14 → 12 ms.

[Filesystem and query study](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P19-storage/README.md) · `1eaf515f` to `1eafd60b`, core v0.15.1. Uah checks files relative to an open directory, sorts only changed runs, reads timestamps and sizes from a smaller index, and groups sessions in index order. Each library contained 4,226 runs in 2,420 sessions. Ordinary prompts were about 160 bytes and long prompts about 9 KiB.

| Median per operation | Ordinary, ms | Long prompts, ms |
| --- | ---: | ---: |
| Read indexed timestamps and sizes | 1.80 → 1.15 | 9.85 → 1.15 |
| Open, reconcile and close | 13.90 → 11.97 | 22.35 → 11.83 |
| Read and group all runs | 8.39 → 6.37 | 23.88 → 18.59 |
| Look up a session ID including open | 13.77 → 11.99 | 22.39 → 12.23 |
| Load the picker | 44.39 → 40.58 | 73.65 → 59.19 |
| Open with four concurrent processes | 21.83 → 19.66 | 46.87 → 21.48 |
| Load the picker with four concurrent processes | 82.77 → 79.62 | 145.39 → 118.31 |

- A warm open allocated **2.99 → 1.47 MiB** and created about 46,721 → 29,811 objects. Picker allocations fell from 14.36 to 12.26 MiB on ordinary prompts and 69.27 to 67.18 MiB on long prompts. The small ordinary four-process timing difference varied between trials.
- The picker took 23.92 → 20.62 ms for 4,200 runs in 100 sessions and 0.73 → 0.73 ms for 24 runs. Grouped rows, picker results, ID lookup, search, tokens and activity matched in all four libraries.
- A separate write fixture measured a warm open at 16.16 → 14.00 ms. Changing one timestamp took 20.06 → 17.88 ms and changing 100 took 33.31 → 31.30 ms. Adding, replacing and removing 100 runs took 24.41 → 22.24 ms, 29.67 → 26.90 ms and 22.19 → 20.01 ms respectively.
- The index added 128 KiB to the ordinary database. Rebuilding the write fixture took 349 → 359 ms and forgetting 100 sessions took 6.7 → 7.1 ms. [All timings, CPU and allocation counts](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P19-storage/medians.csv)

</details>

<details>
<summary><strong>Concurrent agents, history replay and WebSocket follow-ups</strong></summary>

[Concurrent worker study](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P18-workers/README.md) · UAH `1eafdfa0` with core v0.15.1 compared with `1eaf8534` and core `29d461e`. Each process ran `uah exec --stdin` against a local model, paused for two seconds and sent a follow-up on the same connection. Four groups ran per build with identical requests. CPU covers both turns, startup and shutdown. Follow-up time ends at the last answer.

| Workers × records each | Total CPU, ms | Follow-up, ms | Follow-up peak, MiB | Final idle, MiB |
| --- | ---: | ---: | ---: | ---: |
| 8 × 1,995 | 1,703 → 1,432 | 152 → 148 | 308 → 273 | 196 → 210 |
| 16 × 1,995 | 3,573 → 3,206 | 254 → 241 | 647 → 572 | 423 → 426 |
| 32 × 1,995 | 6,624 → 6,334 | 565 → 500 | 1,299 → 1,122 | 849 → 855 |
| 8 × 10,002 | 4,502 → 4,465 | 454 → 447 | 965 → 797 | 248 → 262 |

- **Follow-up peaks fell 12–17%.** First-turn peaks changed by less than 1%. Final idle footprint rose by up to 1.8 MiB per worker. The eight-worker control varied by 2% in CPU and 4% in follow-up time. Two-worker HTTP follow-ups measured 84 → 87 ms uncompressed and 77 → 74 ms compressed. [Worker samples](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P18-workers/workers.csv)
- On 10,002-record histories, a separate three-worker test measured **134.66 → 83.33 MiB allocated per follow-up**, with 177,695 → 157,409 allocations. The first turn stayed at 163 MiB per worker. [Allocation samples](https://github.com/viktordanov/uah/blob/v1.24.2/docs/ledger/P18-workers/allocations.csv)
- **History replay.** Core `1eaf690` skipped copying recovery data during history-only reads. Against v0.15.1, uncached reads allocated 48.6 → 32.8 MiB, inspection 48.3 → 32.5 MiB and forks 54.2 → 38.5 MiB. Full resume and cached history stayed at 48.6 MiB. Fork time rose about 2%. A separate history with 645 pending tool results used 54% fewer bytes. A history without tools stayed flat.
- **WebSocket reuse.** On a 1,000-turn adapter test, core `1eafca1` reduced follow-ups after repeated idle periods from 21.86 to 7.95 ms and 16.18 to 5.53 MiB versus v0.15.1. Fully warm appends stayed at 0.328 MiB. After one pause the first request allocated 16.19 → 5.52 MiB and the next 0.33 → 11.50 MiB as the cache refilled. Over 64 calls total allocations were 36.82 → 37.31 MiB and mean time was 5.79 → 5.74 ms per request. [Core benchmarks](https://github.com/viktordanov/uah-core/blob/v0.15.2/CONTRIBUTING.md#measure-a-change)

</details>

**Full Changelog** [v1.24.1...v1.24.2](https://github.com/viktordanov/uah/compare/v1.24.1...v1.24.2)
