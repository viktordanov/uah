# 203 · Protect interactive sessions during compression

## Summary

**Use the existing Go Zstandard settings on finished event logs.** In [the worker test](zstd.md), four files took 6.28 ms of CPU and 24.40 ms elapsed after removing repeated usage maps. A concurrent batch added a median **0.80 ms** to opening another chat. The older, larger logs added **2.44 ms**. New sessions and the picker stayed near 47 ms.

**Ship readers and restoration first.** Current clients can list a chat whose archived events they cannot open. Restoring plain files recovered every event, the answer and statistics in three synthetic trials. No user histories, installed jobs or product changes were involved.

## What must be done

Keep the first version manual and opt-in. Show eligible files and allocated bytes before any write. Only consider an automatic pass after mixed-version and racing-resume tests pass. UAH controls when to do work. Both hosts need the same reader in uah-core.

### When UAH is in use

1. **Wait for a real turn to finish.** After a top-level interactive run reaches idle with no follow-up, try a nonblocking, state-directory-wide election in the background. Only the winner arms a single cancellable delay. A restored input queue can emit idle during open, so an idle event alone is insufficient. Leave launch, picker, resume, headless runs and exit free of scans, codec setup and scheduled work (`internal/session/runs.go:225–251`, `goal.go:437–446`, `saved.go:237–239`).
2. **Try one quiet minute.** Cancel on input, a new run, session switch or close. Check power and recent activity again before starting. On a laptop, skip battery or unknown power. Start with an hourly cap per state directory. A skipped pass can wait for another real turn. Hold a separate election lock during the delay so a sleeping worker cannot block session or prune locks. These intervals are proposals. One quiet TUI cannot prove all other instances are idle.
3. **Run one short, low-priority process.** Start with one codec worker, four finished files, 16 MiB input and a one-second budget including discovery. Reuse the encoder and decoder within the pass, then exit. Stop between chunks on cancellation and let foreground work win. Advancing a disposable cursor prevents large or busy files from starving later entries. The current family scan reads every name (`internal/session/cachelocks.go:43–72`). Bound discovery and defer any unverified family.
4. **Protect active work.** Require the whole family idle for more than 168 hours. Follow the [ownership and recheck rules](research.md#a-bounded-periodic-pass). Release session locks during compression. Verify every byte, recheck under locks, publish only if fewer blocks are used, and leave the writable journal alone. The older lock trial showed a bypassing writer could lose an append. A foreground open can still report busy during publication (`internal/session/cachelease.go:32–55`). Test that race before enabling any automatic writes.

The delay, battery rule, cancellation and publication are design proposals. This trial measured the cost when a different session opens **during** the worker’s file operations. It did not install a scheduler.

## Foreground measurements

On 2026-12-22, macOS arm64, APFS, Go 1.27.5, `viktordanov/uah@1eaf851d`, `uah-core@v0.16.0`. The [terminal test](foreground_test.go.txt) ran 48 matched blocks, each with a fresh process for every cell. Each column gives median / 95th percentile in milliseconds. “Smaller” omits repeated maps. “Older” retains them. Stress repeats the older batch four times, beyond the proposed cap.

| Visible target | No worker | Smaller · 1.29 MB | Older · 8.74 MB | Stress |
| --- | ---: | ---: | ---: | ---: |
| New session model | 47.23 / 47.98 | 46.74 / 47.28 | 46.75 / 47.65 | 46.88 / 47.75 |
| Picker row | 46.83 / 47.94 | 46.73 / 47.28 | 46.64 / 47.31 | 46.44 / 46.99 |
| Resumed answer | 53.01 / 54.00 | 53.76 / 54.84 | 55.48 / 57.08 | 55.49 / 57.88 |

[All 576 samples](foreground.csv) use the same matcher in a 128 × 42 pseudo-terminal. Timing starts immediately before process launch and ends when the marker appears without the opening message. The fixture has 2,001 runs, 701 sidecars and a warm picker with 193 rows. Only the seeded local chat opens. The index and file cache are warm. A single fake model request seeds the chat. Each condition takes each position equally often. The worker runs in a separate scratch directory on the same volume at `nice +10` with one Go processor. All 432 concurrent samples overlapped worker activity (`foreground_test.go.txt:39–88,91–208`).

Direct resume was slower in 37 of 48 smaller batches and all 48 older batches. The paired median is the median of each block’s difference from idle. The table’s 95th percentile is the 46th sorted observation out of 48. A preliminary 24-block comparison suggested a 2.39 ms direct-resume cost for older logs. The follow-up balances order within each mode and adds the smaller fixture. Small negative differences for new sessions and picker rows provide no evidence of a speedup.

The terminal test includes worker CPU, sync and verification competing for resources. It opens a different, plain chat. It excludes shared-directory scans, publication, codec process launch before its ready signal, contention for the same family, cold storage, and the time to decode an archived session in the TUI. Child CPU in the CSV includes termination. Overlap ends at the earlier of the marker and worker pipe closure.

## Reading an old chat

The [compatibility test](compat_test.go.txt) used a fresh synthetic `uah exec` run with a long Unicode answer. It kept the original safe throughout. All three repetitions produced the following results.

| Probe | Result |
| --- | --- |
| Give the decoded stream directly to both parsers | All seven events matched in each parser. Removing the last byte raised a read error. |
| Keep only the archive at `events.jsonl.zst` where readers look for the run | The picker still found the chat. UAH’s recent page and core’s run loader returned missing-file errors. |
| Put compressed bytes under `events.jsonl` | UAH added seven unexpected prior events and reported runner errors. The core loader returned an empty answer without a load error. |
| Restore the exact plain file | The UAH page matched. Core’s answer and statistics matched. |

**Keep the archive distinguishable.** Install a shared reader and a verified restore-to-plain command before offering any writer. Prefer a plain file while both forms coexist. Stage and verify the archive first, sync it durably and switch only after checking ownership again. Handle interrupted copies, filenames changing during open and downgrade explicitly. A restore must also work without SQLite or picker caches. Test real mixed-version clients before enabling replacement.

The relevant boundaries in these revisions are as follows.

- **Core** opens files in `run/harness/state.go:173–208`. The line parser already accepts a stream (`run/harness/decode.go:315–340`). Reject corrupt, truncated or overlong frames and bound decoded length. Consumers must discard partial results on error. Core would gain the Zstd dependency (`go.mod:5–18`).
- **UAH** lists rows separately from replay (`cmd/uah/tui.go:136–167,181–183`, `internal/store/query.go:113–135,298–322`). Route event decoding, the prior boundary, context estimation and cache stamps through the shared reader (`internal/session/patches.go:37–59`, `prior.go:238–267`, `historycontext.go:168–193`, `cachereader.go:110–129`). The context scan limits reads by file size today. Compressed byte counts cannot serve as decoded lengths. Keep early probes bounded, even if a full integrity check has to wait for replay.
- **Cleanup** in #201 targets the plain name (`uah@1eaf6100`, `internal/session/usageruns.go:47–78`). Keep deletion a separate choice. If both are requested, prune before compression. Report archived files explicitly in a later cleanup preview.

## Reproduce offline

Use a Mac with a local Go module cache. The test binary uses the repository’s isolated CLI harness and a loopback fake provider. The temporary alias exposes the existing unmodified parser only in the compatibility trial. Run the terminal comparison first. The printed job directories are disposable after the run.

```sh
(
  set -eu
  files="$PWD/docs/ledger/203-idle-compression"
  job=$(rtk proxy mktemp -d /private/tmp/uah-203-paired.XXXXXXXX)
  cache=$(rtk proxy mktemp -d "${TMPDIR%/}/uah-203-build.XXXXXXXX")
  rtk proxy printf '%s\n' "$job" "$cache"
  rtk proxy mkdir "$job/host" "$cache/tmp"
  rtk proxy git archive 1eaf851d | rtk proxy tar -x -C "$job/host"
  rtk proxy cp "$files/zstd.go.txt" "$job/host/zstd.go"
  rtk proxy cp "$files/zstd_fixture.go.txt" "$job/host/fixture.go"
  export GOCACHE="$cache/build" TMPDIR="$cache/tmp" GOMAXPROCS=4
  export GOWORK=off GOPROXY=off GOENV=off GOTOOLCHAIN=local SHELL=/bin/bash
  rtk proxy go -C "$job/host" build -mod=readonly -o "$job/zprobe" zstd.go fixture.go
  rtk proxy cp "$files/foreground_test.go.txt" "$job/host/cmd/uah/foreground203_test.go"
  rtk proxy go -C "$job/host" test -mod=readonly -count=1 -v -timeout=5m \
    -run '^TestForeground203$' ./cmd/uah -args -worker203="$job/zprobe" -reps203=48
  rtk proxy printf 'package session\n\nvar StudyDecode203 = decodeEvents\n' > "$job/host/internal/session/study203.go"
  rtk proxy cp "$files/compat_test.go.txt" "$job/host/cmd/uah/compat203_test.go"
  rtk proxy go -C "$job/host" test -mod=readonly -count=3 -v -run '^TestCompat203$' ./cmd/uah
)
```
