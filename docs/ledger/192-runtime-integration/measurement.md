# Performance before v1.24

Measured 2026-12-16 for [192](../RUNTIME-VIEW.md). **Start with replay and shell state.** The large fork allocated 1.26 GiB across the operation. Its sampled peak heap was 472 MiB. On a large resume, half the sampled allocation bytes passed through shell state decoding. Count how often each operation is decoded before changing the parser.

## What was measured

| Role | Exact local revision | Use |
| --- | --- | --- |
| [Control](main.json) | `1eaf704c09863dbd5775b95c23fc06e235854b49` | Local main, after v1.23.2 |
| Accepted previews | `1eafdf389abdaf698eb7d44beab7136c80ae3291` | 186–188 and studies, before taking in main |
| [Start](start.json) | `1eaf9e32bb63402266b9c5869f0ae75905abff0d` | Both parents together, before runtime work. Compare the final UAH build to **this** commit |
| [Core](core.txt) | `1eaf140963fc6d7f414c486927c36ccb86fc79c3` | Separate uah-core v0.12.0, used by both UAH builds with uagent v0.10.0 |

Apple M4 Max, 14 CPUs, macOS 27.3 (26C60) arm64, Go 1.27.5, `GOMAXPROCS=2`, AC power. One run at a time. Both clean UAH trees had identical `tools/perf`, `go.mod` and `go.sum`. No live model, credentials, personal history or desktop activity. The [harness](../../../tools/perf/README.md) runs its fake server in-process and uses the workspace-write sandbox.

Both reports contain 22 scenarios, medians of three executions per metric. Small, medium and large held 108, 1,995 and 10,002 records across 3, 40 and 197 runs. Fixtures are generated afresh. For example, `load/large` logs were 40.27 and 38.30 MiB, with 19.64 MiB sent in each first request. The workload matched by records and runs. The logs were not byte-identical. Exact replay tests need a separate fixed input.

## UAH results

| Large synthetic scenario | Metric | Main | Start |
| --- | --- | ---: | ---: |
| Resume | Submit to first request, ms | 257.96 | 268.80 |
| Resume | Total allocated, MiB | 308.84 | 303.33 |
| TUI | First paint after opening, ms | 33.89 | 34.11 |
| TUI | Key to view, p95 ms | 2.94 | 2.98 |
| Headless turn | Four requests, ms | 573.69 | 557.36 |
| Headless turn | Total allocated, MiB | 557.57 | 550.16 |
| Fork | Parent reply to first child request, ms | 493.97 | 500.13 |
| Fork | Total allocated, MiB | 1,313.57 | 1,292.05 |
| Fork | Sampled peak heap, MiB | 472.10 | 472.35 |
| Memory | Live heap, MiB | 33.64 | 31.59 |
| Memory | Sampled peak heap, MiB | 234.79 | 268.79 |

The large workload deliberately keeps the full history. The headless turn sent 78.76 MiB across four requests. Both builds recorded 27 session syncs for a small turn and 28 for a large one. These counts omit other files and cannot give the cost of a single command. Both `leak/5-runs` results left zero net goroutines and zero open connections. Other scenarios can include idle HTTP connections. Track the higher memory peak (+14.5%) even though it fell below the default alert.

First paint describes opening an existing transcript. First request stops when the fake model receives input. Neither measures the time until a person sees the first word of the next answer. P10 fills that gap. This baseline does not exercise opted-in compaction, side questions or a real provider.

On the clean start revision, `TestPerf_SmallFixtures` passed the [harness limits](../../../tools/perf/perf/perf_test.go) and [`TestForkRerun`](../../../tools/perf/perf/fork_internal_test.go) verified that the child left exactly one copy of its parent's file append. The latter is a correctness requirement even if fewer writes would improve the benchmark.

### Three initial alerts

`perf -compare main.json start.json` exited 3. Kept the original pair and ran [eight extra groups](repeat.json) with the same binaries. Each group is another median of three executions of just these cases. Within each build the table takes the median of four group medians.

| Metric | Initial main → start | Repeat main → start | Repeat change |
| --- | ---: | ---: | ---: |
| `fork/medium` wakeups | 1,096 → 1,502 | 899.5 → 955.5 | +6.2% |
| `memory/small` CPU ms | 94.454 → 128.479 | 122.915 → 122.417 | −0.4% |
| `leak/5-runs` wakeups | 1,894 → 2,920 | 1,996 → 1,874.5 | −6.1% |

None repeated above both thresholds. The repeat used a different scenario order from the full suite, so retain the alerts as observations. Wakeups alone do not establish a leak.

### Where the bytes went

[Selected pprof rows](profile.txt) come from a separate single run of the clean start binary. These are inclusive shares of sampled allocation bytes. Stacks overlap, sampling can lag by garbage collection cycles and the totals differ from the counters above. Never add the rows or subtract the server percentage from the measured heap.

| Path | Share of its scenario | Next check |
| --- | ---: | --- |
| `load/large` → `operation.DecodeShellState` | 50.31% | Count decodes per operation and distinguish completed jobs from active recovery |
| `load/large` → `localfile.decodeRecords` | 21.41% | Compare full replay and a valid checkpoint plus tail |
| `turn/large` → Responses adapter | 25.78% | Split projection, incremental encoding and request buffer copies |
| `fork/large` → `embedded.replay` | 21.85% | Test writing a bounded stream to staging while preserving atomic publication |
| `fork/large` → `fakellm.Server.serve` | 30.07% | Separate model simulation from application changes |

### Core results

Medians of five observations per metric from [12 benchmarks](core.txt). The 90-run benchmark opens the log, resumes, pages through history and appends the first input. It exercises core directly and excludes UAH's checkpoint path.

| Case | ms/op | B/op | Allocations/op |
| --- | ---: | ---: | ---: |
| Resume, 90 runs | 129.804 | 148,584,528 | 245,668 |
| Request body, 1,000 turns, extensions off | 10.048 | 31,444,902 | 26,117 |
| Request body, 1,000 turns, next request | 5.411 | 15,173,760 | 131 |
| WebSocket frame, 500 turns | 3.103 | 291,277 | 65 |

The incremental request still allocates about 14.5 MiB despite the low allocation count. Measure bytes and retained capacity alongside object counts. This comparison alone does not establish a network win.

## Repeat the measurement

Use clean detached worktrees at the revisions above. Put them outside the owner's checkout. Keep a path of similar length for each synthetic home. Run in a fresh shell with dependencies already cached. Set `MAIN`, `START` and `CORE` to the absolute checkout paths. The functions run in subshells so that only the binary sees the private UAH home. Check that the host, Go version and CPU limit match before comparing.

```sh
set -eu
D=$(mktemp -d /private/tmp/uah-124-plan.XXXXXXXX)
mkdir -p "$D/tmp" "$D/results"
build_perf() (
  cd "$1"
  test -z "$(git status --porcelain)"
  git rev-parse HEAD
  mkdir -p "$D/home-$2"
  env GOWORK=off GOPROXY=off GOMAXPROCS=2 SHELL=/bin/sh TMPDIR="$D/tmp" \
    go build -mod=readonly -p 2 -o "$D/perf-$2" ./tools/perf
)
run_perf() (
  cd "$1"
  name=$2
  shift 2
  h="$D/home-$name"
  env -i HOME="$h" UAH_HOME="$h/.uah" CODEX_HOME="$h/.codex" \
    PATH=/opt/homebrew/bin:/bin:/usr/bin:/usr/sbin:/sbin SHELL=/bin/sh \
    LANG=en_US.UTF-8 GOMAXPROCS=2 TMPDIR="$D/tmp" "$D/perf-$name" "$@"
)
bench_core() (
  cd "$1"
  test -z "$(git status --porcelain)"
  git rev-parse HEAD
  env GOWORK=off GOPROXY=off GOMAXPROCS=2 SHELL=/bin/sh TMPDIR="$D/tmp" \
    go test -mod=readonly -p 1 -run '^$' -benchmem -benchtime=250ms -count=5 \
    -bench '^(BenchmarkResumeRunStart|BenchmarkRequestBody|BenchmarkWebSocketFrame|BenchmarkRemoteSSEFramer)$' \
    ./harness/sessionstore/localfile ./harness/llm/responsesapi ./harness/primitives \
    > "$D/results/$2.txt"
)
build_perf "$MAIN" main
run_perf "$MAIN" main -count 3 -out "$D/results/main.json"
build_perf "$START" start
run_perf "$START" start -count 3 -out "$D/results/start.json"
bench_core "$CORE" core
```

Run the following separately from the timed suite. The filter selects `leak/small`, which the report names `leak/5-runs`. The keys in `repeat.json` are the output filenames without the extension. The profile uses a single repetition to avoid overwriting the samples. On this toolchain `go tool pprof` was unavailable, so the commands run the bundled pprof source directly.

```sh
i=0
for name in start main main start main start start main
do
  i=$((i + 1))
  tree=$MAIN
  if [ "$name" = start ]; then tree=$START; fi
  run_perf "$tree" "$name" -count 3 -run '^(fork/medium|memory/small|leak/small)$' \
    -out "$D/results/check-$i-$name.json"
done
run_perf "$START" start -count 1 -memprofile -profiles "$D/profiles" \
  -run '^(fork/large|load/large|turn/large)$' -out "$D/profiles.json"
for case_name in load turn fork
do
  prefix="$D/profiles/$case_name-large"
  env GOPROXY=off GOWORK=off GOMAXPROCS=2 go run -p 2 cmd/pprof \
    -alloc_space -top -cum -nodecount=0 -nodefraction=0.01 \
    -base "$prefix.mem-before.pprof" "$D/perf-start" "$prefix.mem.pprof"
done
```

## Matching final run

1. Preserve these reports. Record the candidate SHA and exact pins in a new results directory. Rerun **start** on the same host and day, then run the candidate. Keep a fresh main comparison if main moved. Time one binary at a time. Stop for a change in power state or serious system load and mark interrupted samples. A local `go.work` trial is provisional. The shipping evidence uses exact tags with `GOWORK=off`.
2. Keep the original suite intact. Check `git diff 1eaf9e32 HEAD -- tools/perf` and benchmark source changes in core. Run unchanged cases with identical definitions on both sides. If the harness changed, use one compatible harness on both revisions in disposable trees and retain its diff. Report added P1, P4, P9, P10 and product cases separately with their own pre-change controls.
3. Set `FINAL` and `CORE_FINAL` to clean UAH and core candidate paths. Run the first block in a fresh scratch directory, then this block. Capture stdout and the comparison exit status. Preserve failures.

```sh
build_perf "$FINAL" final
run_perf "$FINAL" final -count 3 -out "$D/results/final.json"
bench_core "$CORE_FINAL" core-final
"$D/perf-start" -compare -all "$D/results/start.json" "$D/results/final.json"
```

4. Check for identical case and metric sets before interpreting results. [Compare](../../../tools/perf/perf/compare.go) only sees common metrics. Verify run and record counts, request counts and sizes, tool results and fixture shape. Report changes in log bytes. Require 12 matching core cases × 5 observations including allocations, with any additional cases listed separately.
5. The built-in alarm needs both **more than 25%** and the absolute floor, e.g. more than 5 ms latency, 30 ms CPU, 1 MiB or 200 wakeups. Exit 3 triggers investigation. For every alert **and** claimed win, repeat the affected cases in the same balanced order, substituting final for start and start for main. Keep all groups. Compare medians, spread and tails where available. Treat a gain smaller than run-to-run variation or dependent on execution order as inconclusive.
6. Reprofile affected cases on both sides. Report absolute values and deltas for time, total allocation, peak and live heap, syncs, request bytes, leaked resources, RSS and faults where measured. Preserve correctness checks alongside the numbers. A repeated unexplained regression, lost data, leaked side text or repeated tool effect blocks the change regardless of thresholds. Archive the final comparison under 192 before [cleanup](plan.md#cleanup).
