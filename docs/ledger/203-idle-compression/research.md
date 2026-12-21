# 203 · Lossless compression after seven idle days

## Summary

**Start with finished `events.jsonl` files.** For transparent reads on macOS, try LZFSE. It saved **26.3% of all log allocation** on APFS in a synthetic history without repeated usage maps. The original LZVN trial saved 18.9%. macOS supplied the original bytes at the original paths on demand. The [real host checks](wake.md) recovered the conversation and attachment in UAH and exercised the standalone runner.

Compressing the journal as well saved **53.1% with LZFSE** before waking. Replacing it breaks checkpoint identity, the first write expands it again, and an unlocked writer can lose an append. Leave journals, images, operation captures, checkpoints and sidecars alone initially.

## What must be done

**Owner decision.** A read-only allocation preview can reuse the checks from 201. For a portable feature, the recommended next study is a shared Zstandard reader in uah-core and UAH with an explicit recovery and downgrade path. This is the larger change. A macOS-only LZFSE trial on disposable copies is smaller and keeps current readers. It still needs a supported writer. Defer automatic writes until the platform and recovery checks below pass. This study changed no product code and installed no job.

1. [Measured savings and costs](#measured-savings-and-costs)
2. [Which codec to try](#which-codec-to-try)
3. [What survives a wake-up](#what-survives-a-wake-up)
4. [A bounded periodic pass](#a-bounded-periodic-pass)
5. [Platform choices and reproduction](#platform-choices-and-reproduction)

## Measured savings and costs

Source references use `viktordanov/uah@1eafa4ff` and `viktordanov/uah-core@v0.16.0` (`1eafb929`, UAH `go.mod:27`) unless noted. Item 201 refers to UAH `1eaf6b95`.

Five fresh trials per row on local APFS, macOS 27.4 arm64, 2026-12-21. The [storage probe](storage.py.txt) models one journal, four runs, 128 turns, varied tool text, opaque reasoning and a 196,992-byte PNG both inline and under `images/`. The only difference between the two data sets is a growing `attribution.items` map, 16 more keys per turn. Both keep tool estimates. [Wake tests](wake.md) cover the actual CLI.

| Usage maps | APFS LZVN | Allocated log bytes | Saved | CPU / elapsed ms | Peak RSS MiB, worker / helper | Read / append ms |
|---|---|---:|---:|---:|---:|---:|
| Absent | None | 2,617,344 | — | — | 22.8 / — | 1.06 / 0.12 |
| Absent | Events | 2,121,728 | 18.9% | 38.8 / 39.2 | 22.8 / 8.1 | 1.09 / 0.10 |
| Absent | Both | 1,609,728 | 38.5% | 55.8 / 47.3 | 22.7 / 12.7 | 1.16 / 1.21 |
| Present | None | 17,494,016 | — | — | 22.8 / — | 6.41 / 0.15 |
| Present | Events | 10,739,712 | 38.6% | 83.8 / 44.7 | 22.7 / 16.9 | 6.40 / 0.13 |
| Present | Both | 4,149,248 | 76.3% | 140.4 / 59.8 | 22.8 / 23.4 | 6.59 / 6.54 |

Medians except memory maxima. Allocation sums `st_blocks × 512` for the five logs, excluding the unchanged external PNG. Snapshots and shared extents can reduce actual space freed. UAH's existing report counts apparent bytes (`internal/session/disk.go:46`). Those stayed at 2,605,651 and 17,487,723 bytes respectively.

These costs belong to a prototype maintenance worker and macOS, outside core. CPU sums user and system time including `ditto`. RSS shows separate process peaks including Python. Timings include staging, comparing every byte, syncing and renaming. They exclude discovery, locking and fixture setup. Wake measures a warm sequential read with SHA-256, then journal open, truncate to size, append and sync. The first write cleared compression. An independent rerun matched both event savings. With maps and both logs compressed it measured 4,136,960 bytes and 7.92 ms for the append. These small warm trials cannot predict cold startup (`storage.py.txt:15–62,73–143,157–172`).

**Account for [199](../199-usage-logs/legacy.md) and [201](../201-usage-prune/verification.md) separately.** Core `1eaf14fd` filters future writes (`harness/coordinator/usage.go:9–31`). Item 201 writes a fresh plain file on explicit historical cleanup (`internal/session/usagerewrite.go:124–184`). [Removing 36 logical bytes](wake.md) grew a compressed event from 4,096 to 61,440 allocated bytes. If separately requested, do cleanup first. Compression alone must retain every map. After omission LZVN saved another **495,616 bytes** on events. LZFSE saved **688,128 bytes** on the same input. Never add the two fixture savings.

## Which codec to try

The first trial used `ditto --hfsCompression`. Inspecting all ten synthetic files on a fresh run found [APFS type 8, LZVN](https://github.com/libyal/libfsapfs/blob/ad7abb8d79f60f829b2e4960518095ebb2de1c72/documentation/Apple%20File%20System%20%28APFS%29.asciidoc#L1954-L1963). The second trial used `libcompression` to create new, disposable type 12 LZFSE copies with [64 KiB blocks](https://github.com/CryogenicPlanet/agent-compress/blob/866a85614cf7fabbd061dde4aca8db6a83f343dd/src/core/decmpfs.ts#L1-L18). Both retained ordinary file access. No media substitution was involved.

The [comparison](codecs.py.txt) measured each file separately. **Only the four finished logs change in the space columns.** Savings use the original five logs as the denominator, including the untouched journal. CPU is the median of five passes encoding and verifying all five files without repeated usage maps, including helper launches. LZFSE runs in process. Compare these as trial costs. The timings do not predict production throughput.

| Method | Event bytes allocated without maps | Total saved without maps | Total saved with maps | CPU per full pass |
| --- | ---: | ---: | ---: | ---: |
| APFS LZVN | 806,912 | 18.9% | 38.6% | 54 ms |
| APFS LZFSE | 614,400 | 26.3% | 43.0% | 15 ms |
| Zstandard 1 | 552,960 | 28.6% | 46.6% | 33 ms |
| Zstandard 3 | 585,728 | 27.4% | 46.5% | 33 ms |
| Zstandard 9 | 577,536 | 27.7% | 46.6% | 45 ms |
| Zstandard 19 | 544,768 | 29.0% | 46.7% | 335 ms |
| XZ 6 | 532,480 | 29.4% | 46.9% | 354 ms |
| XZ 9 | 532,480 | 29.4% | 46.9% | 365 ms |
| XZ 9 extreme | 528,384 | 29.6% | 46.3% | 406 ms |
| Brotli 11 | 507,904 | 30.4% | 46.9% | 2,160 ms |

**XZ 9 tied XZ 6.** On finished logs, [extreme mode](https://tukaani.org/xz/man/xz.1.html) saved one extra 4 KiB block without the maps and used 88 KiB more with them. Brotli 11 saved 44 KiB beyond Zstandard 1 without maps. Zstandard 22 tied level 19 in both space columns. The file contents and allocation units affect the ranking.

**For portability, start with Go Zstandard.** A separate round trip on the four synthetic event files without maps used UAH's pinned `github.com/klauspost/compress` v1.20.3 (`go.mod:20`). Reuse the network encoder settings from `internal/engine/embedded/compress.go:32–41` with one worker, a 2 MiB window and lower memory use. For each file, call `ResetContentSize`, stream the bytes, close, sync and measure the allocation. Compare every decoded byte with the original. `SpeedDefault` used 610,304 bytes, `SpeedBetterCompression` 573,440 and `SpeedBestCompression` 561,152. The last step gained just 12 KiB. Each portable format needs explicit reader support.

## What survives a wake-up

- By default each new run reserves a fresh directory. Core closes the old event log before writing the final summary and releasing the session lock. Readers can expand individual files on demand without restoring the whole session (core `run/harness/harness.go:144–148`, `state.go:74–87`, `process.go:229–258`, `run.go:71–90`).
- SQLite reconciles summaries. The picker can consult sidecars and transcripts. Paging, prior-history boundaries, patches and standalone replay read the existing paths. Keep files directly readable even after losing every cache (`internal/store/README.md:17,23–25`, `internal/session/pickercache.go:17–79`, `pages.go:113–150`, `prior.go:241–256`, `patches.go:37–53`, core `run/harness/state.go:173–208`).
- Core checks the journal's device and inode before hashing its prefix. A new inode forces full replay even with identical bytes. Rewinds already require full replay. Never weaken validation (core `harness/sessionstore/localfile/checkpoint_unix.go:13–17`, `checkpoint.go:145–175`, UAH `internal/engine/embedded/resume.go:65–80,107–152`, `sessionlog_open.go:46–54`).
- [agent-compress 0.1.1 at 866a856](https://github.com/CryogenicPlanet/agent-compress/tree/866a85614cf7fabbd061dde4aca8db6a83f343dd) [writes and verifies macOS compression](https://github.com/CryogenicPlanet/agent-compress/blob/866a85614cf7fabbd061dde4aca8db6a83f343dd/src/platform/lzfse.ts#L196-L260) using LZFSE and filesystem metadata. Its [separate media rewrite](https://github.com/CryogenicPlanet/agent-compress/blob/866a85614cf7fabbd061dde4aca8db6a83f343dd/src/platform/media-io.ts#L277-L317) substitutes references or stand-ins. That changes what a normal reader sees. UAH already resolves content-addressed image references during request construction (`internal/images/store.go:49–75,99–114`, `internal/engine/embedded/images.go:34–43,99–114`). Preserve every inline value and external file.

## A bounded periodic pass

1. **Schedule one worker per state directory.** An opt-in daily command could use one nonblocking lock per state directory, avoiding a timer in every UAH process. Try at most four files, 16 MiB of input and one second per pass. Skip oversized files and count them in the preview. These are proposed limits. Advance a disposable cursor past skipped entries. Stop on cancellation or low space. Bound discovery too. The current family scan reads all names (`internal/session/cachelocks.go:49–78`). Use incremental discovery and defer candidates whose ownership cannot be fully verified.
2. **Require strictly more than 168 hours.** Compare the newest reliable session activity to a fixed cutoff with `Before(now.Add(-168*time.Hour))`. Include creation, last activity, committed journal time, lease and relevant file mtimes, and run timestamps across the session. A recent run protects older events. Skip missing, conflicting, future, unfinished or uncertain activity. Require matching request, completed summary and journal owner. The reference [samples open paths and file ages](https://github.com/CryogenicPlanet/agent-compress/blob/866a85614cf7fabbd061dde4aca8db6a83f343dd/src/services/pipeline.ts#L53-L69). UAH has stronger signals (`internal/session/cachefamily.go:61–94`, `diskactivity.go:17–31`, 201 `internal/session/usageruns.go:47–95`).
3. **Skip busy families.** Take the prune directory lock to serialize publication with 201. Try exclusive `.cache-use` and `.lock` locks across the family without waiting. The harness locks only a run. UAH's lease spans turns and shutdown. An alias can hold a lease without updating its time. Adopt 201's directory guard for unleased aliases. Record reopen activity reliably or skip uncertain cases (`internal/session/cachelease.go:14–60,77–93,135–147`, `cachelocks.go:17–28,265–310`, 201 `internal/session/cachelease.go:53–77`, core `run/harness/lock.go:11–33`, `run.go:71–90`).
4. **Publish one verified copy.** Snapshot under locks, release them for slow work, then reacquire and recheck identities, activity and ownership. Skip links, unsafe directories, partial logs and compressed files. Stage privately on the same volume from a checked descriptor. Require preserved metadata, compression flag, fewer blocks and identical contents. Sync, rename atomically, sync the directory. Remove only proven private leftovers. A racing resume may briefly see busy during publication. Test retry before enabling automation (`internal/session/diskfiles.go:29–57,210–253`, 201 `internal/session/usageprune.go:139–202`, `usagestage.go:28–60`).

The [lock model](storage.py.txt) at lines 175–262 skipped ages of 168 hours and 168 hours minus 1 ns. It accepted 168 hours plus 1 ns. Busy lease, runner and alias-directory locks blocked publication. A simulated resume appended between checks and kept its bytes. Exiting just before or after rename retained every log and PNG byte for either target. An unlocked writer through an old descriptor **lost its later append from the named journal**. Raw runner access can bypass the supervisor (core `cmd/internal/agentrunner/run.go:287–298`). The model cannot certify coordination with such writers.

## Platform choices and reproduction

On macOS [volume support describes transparent reads](https://developer.apple.com/documentation/foundation/urlresourcekey/volumesupportscompressionkey). The installed `/usr/share/man/man1/ditto.1:220–228` scopes `--hfsCompression` to system-file installation and backup. This study found no documented general-purpose writer for this use. In the sandbox `ditto` exited successfully with a zero-length destination and no compression flag. The probe rejected it. The type 12 trial writes filesystem metadata directly on fresh test files. This is also an experimental path. **Require a supported writer before shipping.** Require a verified write/read capability on the target volume. Skip unsupported environments. Linux [Btrfs recompression](https://btrfs.readthedocs.io/en/latest/Defragmentation.html) can break shared extents.

Portable Zstandard level 3 produced verified archives totaling 1,155,072 bytes without maps and 1,204,224 with them (`storage.py.txt:91–99`). These are alternative file allocations only. A new format needs versioned readers in both hosts, migration, corruption handling and a downgrade path. Existing direct readers cannot open archives transparently.

From the checkout on macOS with Python 3.9+ and `zstd` (tested 3.9.6 and 1.6.0), run offline in a private local APFS directory.

```sh
job=$(rtk proxy mktemp -d /private/tmp/uah-203.XXXXXXXX)
rtk proxy cp docs/ledger/203-idle-compression/storage.py.txt "$job/storage.py"
(cd "$job" && rtk proxy python3 -I storage.py)
```

For the codec comparison add `brotli`, `gzip` and `xz` (tested with XZ Utils 5.8.5) to the available tools. Run the following in the same shell. Each row gives the map flag, codec, original allocation, allocation with only events compressed, allocation with both compressed and CPU milliseconds including verification (`codecs.py.txt:51–84`). The type 8 assertion makes a change in the system default visible.

```sh
rtk proxy cp docs/ledger/203-idle-compression/{codecs,storage}.py.txt "$job/"
(cd "$job" && rtk proxy python3 -I codecs.py.txt)
```

Before shipping, test power cuts, full disks, hostile path swaps, ACL and extended-attribute preservation, backup restoration and repeated scheduling on large stores. The probe passes trusted synthetic paths directly to `ditto`. Neither production path handling nor other filesystems were tested.
