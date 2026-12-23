# 203 · Go Zstandard on finished events

## Summary

**Reuse UAH’s `SpeedDefault` settings in a short-lived maintenance process.** On four synthetic event files without repeated usage maps, one verified pass took **6.28 ms CPU / 24.40 ms elapsed** and reduced five-log allocation by **26.6%**. The first read of all four archives took 0.99 ms with warm files. These are isolated codec and file costs. Neither host ran in this test.

## What must be done

Keep launch and resume free of maintenance. Give one worker a bounded pass, reset the same encoder and decoder between files, then exit. The second batch on that worker took only 0.46–1.54 ms less at the median. That gives little reason to keep one alive per session. The [main study](research.md) covers scheduling, the seven-day rule and host integration. Ship readers and a restore path before replacing any original.

`viktordanov/uah@1eaf851d` pins `github.com/klauspost/compress@v1.20.3` and `viktordanov/uah-core@v0.16.0` (`go.mod:20,27`). The network path already uses one encoder, a 2 MiB window and low memory. Its output buffer and pool belong to HTTP (`internal/engine/embedded/compress.go:32–65`). The [probe](zstd.go.txt) writes directly to a temporary file. Scheduling and staging belong to UAH. A shared event reader would add the dependency to core (core `go.mod:5–18`, UAH `docs/design/model.md:14–18,29–33`).

## What the worker costs

Local APFS, macOS 27.4 arm64, Go 1.27.5, 2026-12-22. Nine fresh processes per row, alternating order, `GOMAXPROCS=1`. Times are first-batch medians. RSS is the largest process high-water mark by the end of that batch, including Go. Each pass creates four separate frames, syncs and checks each against its source, then removes its temporary file. Times exclude process launch, fixture creation, discovery, locks, publication and directory sync (`zstd.go.txt:25–50,78–104,146–192`).

| Repeated maps | Go level | Event allocation after, bytes | Saved across five logs | CPU ms | Elapsed ms | Peak RSS MiB |
|---|---|---:|---:|---:|---:|---:|
| Absent | Fastest | 610,304 | 26.4% | 5.15 | 23.05 | 7.39 |
| Absent | **Default** | **606,208** | **26.6%** | **6.28** | **24.40** | **9.02** |
| Absent | Better | 573,440 | 27.9% | 7.13 | 24.82 | 12.09 |
| Absent | Best | 561,152 | 28.3% | 29.91 | 48.26 | 42.38 |
| Present | Fastest | 688,128 | 46.0% | 11.45 | 29.92 | 11.72 |
| Present | **Default** | **663,552** | **46.2%** | **11.89** | **30.45** | **13.69** |
| Present | Better | 602,112 | 46.5% | 14.90 | 33.41 | 16.34 |
| Present | Best | 581,632 | 46.6% | 48.78 | 66.30 | 46.73 |

The [fixture](zstd_fixture.go.txt) models 128 turns, including opaque reasoning, tool output and an inline PNG (`zstd_fixture.go.txt:17–71`). The journal and external image stay untouched. Input is logical bytes. Allocations use `st_blocks × 512` and exclude the external image. Savings assume the verified archives eventually replace their originals. The probe keeps all originals. Snapshots and shared extents can reduce physical space recovered.

| Repeated maps | Event input bytes | Event allocation before | Five logs before | Default saves | Largest temporary file allocated |
|---|---:|---:|---:|---:|---:|
| Absent | 1,294,618 | 1,302,528 | 2,617,344 | 696,320 | 323,584 |
| Present | 8,735,654 | 8,740,864 | 17,494,016 | 8,077,312 | 331,776 |

Without maps, Fastest saved about 1 ms CPU at the cost of one extra block. Better saved another 32 KiB without maps or 60 KiB with them over Default. Best took over 42 MiB of memory for another 12 or 20 KiB beyond Better. Treat the two histories as alternatives. Compression preserves every map.

**Earlier results are separate.** The Go generator uses Go’s random stream and a 197,021-byte PNG, adding 80 logical bytes across five logs versus `storage.py.txt:15–62`. Both baselines occupy the same number of blocks. On the earlier input without maps, Go Default used 610,304 bytes, the Zstandard 1 CLI 552,960 and XZ 6 CLI 532,480 (`uah@1eaf851d`, `docs/ledger/203-idle-compression/research.md:44–61`). The CLI timings included helpers and the journal (`codecs.py.txt:51–84`). Go’s levels are approximate mappings (`klauspost/compress@v1.20.3`, `zstd/encoder_options.go:160–185`).

## Reuse and recovery

| Repeated maps | Worker’s second batch CPU / elapsed ms | Peak RSS with new codecs per file, first batch MiB | Plain read ms | Decode ms | Reused decode ms |
|---|---:|---:|---:|---:|---:|
| Absent | 5.57 / 23.94 | 14.80 | 0.203 | 0.989 | 0.792 |
| Present | 10.64 / 28.91 | 16.98 | 0.964 | 2.222 | 1.753 |

Default throughout. Each read streams four warm files to discard, checks decoded length against the original and includes file opens. Plain and decode each start in a fresh process. Reused decode repeats on the same decoder. Maximum first-read RSS rose from 4.33 to 5.69 MiB without maps and 4.30 to 8.97 MiB with them. No JSON parsing, replay, cold storage or seek cost was measured (`zstd.go.txt:106–123,146–192`).

**Require the end of the stream.** All eight files recovered byte for byte. All 40 altered inputs failed verification, including empty input, half a frame, one byte missing, a flipped checksum and a duplicated frame. Each intact stream passed again after those failures (`zstd.go.txt:52–76,195–215`). A second valid frame can carry its own checksum. Here the original catches the extra bytes. A reader needs an independent expected length or equivalent check, bounded output and an error surfaced before trusting partial history. A decoder window alone limits back-references (`klauspost/compress@v1.20.3`, `zstd/decoder_options.go:85–90,144–150`).

The worker checks a four-file, 16 MiB input budget and a one-second deadline before each file. A file in progress can exceed the deadline. Two extra `load` controls used a three-byte `{}\n` event and a sparse 16 MiB + 1 byte event as `nomaps/events0.jsonl` in separate disposable directories with a dummy `nomaps/journal`. Both stopped with the expected assertion (`no savings` or `batch limit exceeded`) and left only the original files. A real pass should skip and advance. No live cancellation, eligibility checks or durable replacement were tested.

## Reproduce offline

From the checkout on macOS with the pinned module cached, run this in Bash or zsh. The `save` mode retains archives solely for the read and corruption tests.

```sh
job=$(rtk proxy mktemp -d /private/tmp/uah-203-zstd.XXXXXXXX)
rtk proxy cp go.mod go.sum "$job/"
rtk proxy cp docs/ledger/203-idle-compression/zstd.go.txt "$job/zstd.go"
rtk proxy cp docs/ledger/203-idle-compression/zstd_fixture.go.txt "$job/fixture.go"
(
  cd "$job" || exit 1
  set -e
  rtk proxy env GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOWORK=off \
    GOCACHE="$job/go-build" go build -mod=readonly -o zprobe zstd.go fixture.go
  export GOMAXPROCS=1
  rtk proxy ./zprobe fixture
  for d in nomaps maps
  do
    rtk proxy ./zprobe save default "$d" 1
    rtk proxy ./zprobe check default "$d" 1
  done
  for run in 1 2 3 4 5 6 7 8 9
  do
    dirs=(maps nomaps)
    trials=(load:fastest load:default load:better load:best fresh:default plain:default decode:default)
    if [ $((run % 2)) -eq 0 ]
    then
      dirs=(nomaps maps)
      trials=(decode:default plain:default fresh:default load:best load:better load:default load:fastest)
    fi
    for d in "${dirs[@]}"
    do
      for t in "${trials[@]}"
      do
        rtk proxy printf "%s %s %s\n" "$run" "$d" "$t"
        rtk proxy ./zprobe "${t%:*}" "${t#*:}" "$d" 2
      done
    done
  done
)
```

`READY` gives the journal allocation. Each following row gives the batch number, input bytes, original event allocation, archive allocation, largest staged allocation, CPU ms, elapsed ms and peak RSS MiB. Compare batch 1 across processes, then batch 2 for reuse. `fresh` recreates both codecs for each file. For the contention control, run `rtk proxy env GOMAXPROCS=1 ./zprobe load default maps 50` from the generated fixture directory. This deliberately runs 50 batches back to back. Remove the disposable job directory after collecting results.
