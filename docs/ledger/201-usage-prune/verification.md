# 201 · Historical usage cleanup

## Summary

`uah sessions prune --usage-items --bytes` previews the space occupied by per-item usage in closed histories and finished run logs. Add `--older-than 14d` to exclude recent activity. Without an age filter it checks every age. Only `--delete` rewrites files. Keep a backup if the per-item breakdown matters.

On a synthetic pair of logs built to reproduce [#26](https://github.com/viktordanov/uah/issues/26), the command removed **371,902,186 bytes**. A repeat removed zero. Actual savings depend on provider data. No personal logs were opened or changed.

## What must be done

Review `viktordanov/uah@1eaf6100` on `ledger/201-usage-prune`. This command is a local maintenance operation. To stop the same data accumulating in new runs, release [item 199](../LEDGER.md#199--stop-quadratic-usage-logs) in uah-core, then update the UAH pin. The cleanup works with the released core and needs no change to the journal format, SQLite schema or provider.

## What survives

| Check | Result at `1eaf6100` |
| --- | --- |
| Preview, age filter and retry | CLI flags and `stats --json` passed. Preview and excluded files matched the original bytes. Apply matched the same bytes minus the targeted field and its comma. The next run resumed. See `cmd/uah/sessionsprune_test.go:92,218`. |
| Narrow deletion | Only object-valued `Response.Usage.Raw.attribution.items` on model responses qualifies. Tool estimates, large integers, unrelated `items` keys, formatting and operation records survived. Ambiguous keys and incomplete records blocked replacement. See `internal/session/usageitems.go:26,80,116` and `usageitems_internal_test.go:22,57`. |
| Compaction, statistics and fork | With a now-stale checkpoint, both loaded runs, three statistics entries and the tool estimate survived. Parent and child both saw the summary and recent prompt. The command wrote one line in total. See `internal/engine/embedded/usage_prune_test.go:18`. |
| Earlier trial repeated | Repeated [the synthetic trial](../199-usage-logs/legacy.md) with a real session sidecar and `session.PruneUsage` replacing the fixture-only edit. Six 2,048-key maps saved 699,462 bytes on each of three trials. The first went from 715,780 to 16,318 bytes. |
| Unsafe or busy files | Links, unsafe permissions, conflicting run ownership, partial records, active relatives, concurrent changes and cancellation kept the originals. See `internal/session/usageprune_internal_test.go:42,78,121,156,274`. |

**Review fixes.** The first scoped review found a missing lease on alias opens and abandoned copies after forced exit. Both failed under test before `1eafc46c`. A shared lock now excludes all prunes while a session through a directory alias lacks a lease. A retry verifies the private staging file against the exact output prefix before discarding it. Mismatches and links stay untouched. The follow-up review confirmed both fixes and found a filename limit. A 255-byte history name failed before `1eaf6100` and now passes. See `internal/session/cachelease.go:32`, `usagestage.go:17` and `usagestage_internal_test.go:34,57,66,116`.

**Limits.** A malformed family graph can stop discovery. A journal line over 32 MiB including the newline or run metadata over 8 MiB prevents processing that file. Skipping a history excludes its events. Each replacement needs space for one smaller copy. UAH syncs the file, renames it and syncs its directory. A later failure leaves earlier replacements in place. Retry the command after resolving any skips. Tests simulated interrupted writes by closing descriptors without cleanup. Physical power loss and other filesystems remain untested. See `internal/session/usageprune.go:56,124,167`, `usagerewrite.go:16,91,170` and `usageruns.go:49`.

## Measurements

One local trial per row, macOS arm64, Go 1.27.5, `GOMAXPROCS=3`, 2026-12-21. Timings cover `PruneUsage` with file sync enabled, excluding fixture setup. Other local tests could affect them. Sizes count logical bytes.

| Synthetic input | Preview | Apply | Reclaimed | Second pass |
| --- | ---: | ---: | ---: | ---: |
| 256 responses per log, 96 additional items per response | 947 ms | 955 ms | 371,902,186 B | 0 B |
| 12 sessions, 60 finished runs | 15 ms | 0.71 s | 2,520 B | 0 B |
| 120 sessions, 600 finished runs | 163 ms | 7.90 s | 25,200 B | 0 B |
| 240 sessions, 1,200 finished runs | 389 ms | 15.23 s | 50,400 B | 0 B |

The large pair went from 372,018,296 to 116,110 bytes. Go heap sampled every 5 ms peaked at 7.12 MiB in preview and 6.90 MiB on apply, including about 0.5 MiB already live. Sampling can miss peaks and excludes other process memory. Cumulative allocations were about 1,187 MiB per pass. A separate profile showed duplicate-key tracking in the JSON decoder as the main contributor. Retain the check to avoid editing ambiguous records.

The 1,440 small logs stress bookkeeping and per-file sync. An exploratory version rescanned the entire family graph and cache registry before each replacement. It allocated 258.73 MiB on apply. Reading the graph once and checking only related files and the store before publication used 16.05 MiB. Apply still took seconds. The command runs only on request.

## Reproduce

From the checkout containing this note, use a temporary archive with the [synthetic fixture](verification_test.go.txt). Allow about 500 MB for the archive and temporary histories in addition to the Go build cache. The production tests use disposable state and a fake provider.

```sh
job=$(rtk proxy mktemp -d /private/tmp/uah-201.XXXXXXXX)
rtk proxy git archive 1eaf6100 | rtk proxy tar -x -C "$job"
rtk proxy cp docs/ledger/201-usage-prune/verification_test.go.txt "$job/internal/session/trial201_internal_test.go"
rtk proxy env GOPROXY=off GOWORK=off SHELL=/bin/bash GOMAXPROCS=3 go -C "$job" test -mod=readonly -p 3 -count=1 -v -run '^TestUsageScale' ./internal/session
```

Run `go test -race -count=1 -run '^Test(Usage|SessionsPrune|PruneUsageBeforeCheckpoint)' ./internal/session ./cmd/uah ./internal/engine/embedded` on the branch. Focused race checks passed with pinned uah-core v0.16.0 and with `viktordanov/uah-core@1eaf14fd` through a temporary `-modfile`. The committed module files stayed unchanged.
