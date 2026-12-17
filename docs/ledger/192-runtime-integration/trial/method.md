# Repeating the local comparison

[Results](../results.md) · [Starting measurements](../measurement.md) · [Rebuild the local pair](../handoff.md#rebuild-the-cli)

Use clean detached trees at the start and candidate revisions in the handoff. Select the measured UAH revision for the original comparison and the preview revision for the updated one. Keep the Go workspace in a separate directory. Run the original [measurement procedure](../measurement.md#repeat-the-measurement) on both sides. For this trial only, use the absolute path of the workspace for `GOWORK` on the UAH candidate. The earlier product build and both standalone core runs use `GOWORK=off`. Shipping checks require a tagged dependency and no workspace.

## Original reports

`rebase.json` is a fresh run at `1eaf9e32`, with the same source, dependencies and scenario definitions as `start.json`. `final.json` is the product at `1eafb061` using core `1eafc93`. Both reports include their Go version, platform, date and source revision. Each metric is the median of three executions. The only change under `tools/perf` is an added test file. The original CLI and all 22 scenarios are unchanged.

Run `perf -compare -all rebase.json final.json` with either CLI from `tools/perf`. It flags changes over 25% **and** over the per-metric floor. First check that case names, metric keys, record counts, run counts and request counts match. The comparator skips missing cells, request sizes and several descriptive metrics. Check those separately. Request arrival time includes different work for WebSocket and HTTP.

## Controls with the same recorded inputs

The original suite generates its own two turns per launch. To replay a single template across processes, run the earlier `perf` with `-keep -count 1 -run '^load/small$'` in a clean, disposable home. Point `UAH_PERF_RECORDED` at the resulting `record` directory for **both** builds. Only inside a throwaway copy of [fixture.go](../../../../tools/perf/perf/fixture.go), insert this at the start of `Record` and use `-overlay` to supply that file in both worktrees.

```go
	// Read one recorded, synthetic template instead of rerunning its tools.
	if frozen := os.Getenv("UAH_PERF_RECORDED"); frozen != "" {
		home := filepath.Join(frozen, "home", ".uah")
		files, err := filepath.Glob(filepath.Join(home, "sessions", "*.session.jsonl"))
		if err != nil || len(files) != 1 {
			return nil, fmt.Errorf("expected a single synthetic session")
		}
		sid := strings.TrimSuffix(filepath.Base(files[0]), ".session.jsonl")
		return readTemplate(frozen, home, sid)
	}
```

The input session file in this run had SHA-256 `a306bf4baf64f38f144862db4753a60e9a0d02aac567020506eea7fe7e25bff9`. Each new recording has fresh paths, IDs and times. The harness still rewrites those values on expansion. Keep roots similar in length. Check the actual number of bytes and requests again before accepting a new pair.

Run one job at a time on AC with `GOMAXPROCS=2`, `-p 2`, no network dependencies and synthetic homes. Check power between groups. Run candidate, start, start, candidate, start, candidate, candidate, start. Each version has four groups. Compare the median of their medians. CSV columns give the minimum and maximum group medians and the four values per side in time order. With only four groups, small overlapping changes provide little evidence of a speedup. Percent change is blank for a zero denominator.

| Evidence | Package or program | Selector | Per group |
| --- | --- | --- | --- |
| [paired.csv](paired.csv) | UAH `tools/perf` | Entire CLI suite | `-count 3` |
| [storage.csv](storage.csv) | Core `harness/sessionstore/localfile` and `harness/llm/responsesapi` | `BenchmarkResumeRunStart`, `BenchmarkPublishHistory`, `BenchmarkWebSocketFrame` | `-benchtime=250ms -count=5` |
| [provider.csv](provider.csv) | Core `harness/llm/responsesapi` | `BenchmarkRespondHistory` and `BenchmarkRespondFallback` | `-benchtime=40x -count=5` |
| [controls.csv](controls.csv) | UAH `tools/perf/perf` | `^BenchmarkRuntime` | `-benchtime=1x -count=5` |
| [fork.csv](fork.csv) | Isolated UAH fork probe in `tools/perf/perf` | `^BenchmarkLocalFork$` | `-benchtime=1x -count=3` |
| [body.csv](body.csv) | UAH `internal/engine/embedded` | `^BenchmarkProviderBody$` | `-benchtime=250ms -count=3` |

For the [short-turn follow-up](wakeups.csv), use the same fixed setup, `-count 7` and `-run '^turn/small$'`. Run the eight groups in the order above, then repeat in reverse. Each side has eight group medians from 56 turns.

For benchmarks use `go test -mod=readonly -run '^$' -benchmem -bench …` with the package selector. To separate builds, use `go test -c` and the equivalent `-test.` flags in each package's directory. The control overlays add only the candidate's new test files to the older tree, alongside the fixture overlay for UAH. Core adds `publish_internal_test.go` and `history_bench_test.go`. UAH adds `runtime_internal_test.go`, `request_body_bench_test.go`, `resume_timing_test.go` and `resume_timing_export_test.go`. For the separate fork probe, overlay [the same probe](localfork.go.txt) as `localfork_internal_test.go` in both builds. Set up a parent and a real call before starting the timer. Measure `Engine.Fork` through durable publication, then reopen the child in core and check that the call itself was excluded. There are no model requests in the timed block. No production code is backported.

[original-core.csv](original-core.csv) preserves the 12 original cases from the independent five-observation comparison. The raw body constructor and frame benchmarks are different from the loopback transport. In `BenchmarkRespondHistory`, cold clears the encoding cache on an open connection. Append adds a message per iteration, so match the exact iteration count. The endpoint drains requests without decoding user text. Fallback rejects one upgrade per new transport. The UAH body cases measure local request preparation only. Run both compiled `BenchmarkProviderBody` binaries with the start revision's `internal/engine/embedded` directory as their working directory. `madeUpBody` reads `transport.go` there. Its SHA-256 must be `9337b16b20dfec592d50756098f8fa9f8a71e149181739156298b5b94f36fa0b`. The pilot used two source versions and is excluded.

## Release pin comparison

The [application samples](release-scenarios.csv) keep one row per scenario and metric, including session size, record count and run count. The first three data columns are independent runs with their own recordings. `owner` is local main at `1eafba9d`, `start` is the [original baseline](../measurement.md) at `1eaf9e32` and `final` is the pinned tree at `1eafbf5f`. Each value is the median of three executions. Each side ran on AC with Go 1.27.5 on macOS arm64, two Go processors, isolated homes and the workspace disabled.

For all three builds use the `final` versions of the following files with Go's `-overlay` option in the two control checkouts. This keeps the fake server's allocation and process accounting consistent. No UAH runtime files change.

- `testing/fakellm/fakellm.go` and `testing/fakellm/socket.go`
- `tools/perf/perf/memory.go`, `sys_darwin.go`, `sys_linux.go` and `sys_other.go` in the same directory

For columns `r1-final` to `r8-start`, use the [recording overlay](#controls-with-the-same-recorded-inputs) in all builds and the same session recorded on `start`. The source session file had SHA-256 `40cc43ecca4b46eebe948c846cce9c7ee965e18f26ee6d2612e53424475358c1`. Each group used a separate temporary directory. Repeated paths and timestamps can change the expanded byte count. Compare the median of each side's four group medians and check the range. Keep the independent columns out of that calculation.

The [core samples](release-core.csv) follow the [standalone command](../measurement.md#repeat-the-measurement), five observations per case. The [worker samples](release-workers.csv) compare v1.23.3 directly with the workspace trial, a separate experiment described in [the release checks](../release-checks.md#from-v1233-to-the-combined-preview).

## Current main

After PR #18 arrived, the [updated main](owner.json) at `1eaf45dd` and [join](joined.json) at `1eafff50` used the same recorded template, `-count 3` and the unchanged CLI cases above. Run `perf -compare -all owner.json joined.json`. This last pair is a compatibility check. Keep the eight-group comparison as the main evidence for gains.

## Product studies

- [First painted answer](resume.csv) uses `BenchmarkResumePaint` in `internal/engine/embedded`. Run one of `socket`, `delayed`, `http`, `fallback`, `checkpoint` and `replay` per process with `-benchtime=30x -count=1`. Alternate which build goes first. A test overlay adds the fake server's parse time and prints raw samples after each loop. The other timings are the committed ones. Sorted indices 15 and 28 of 30 give p50 and p95. Cold starts a new session connection. Warm submits a follow-up. Neither purges the filesystem cache. The scripted 50 ms delay and 30 Hz rendering affect both. Individual spans overlap.
- [History](history.csv) uses five processes per version and fixture in alternating order. `samples` has 197 runs and `ten` has 1,962. Each pair reads the same files. The 118×38 terminal opens, searches all runs including a 40 ms debounce, visits every 32nd match, returns to the original tail and redraws 100 times. Compare ordered match and sampled frame hashes. The jump and redraw percentiles are medians of the per-process percentiles. RSS is process high water on macOS. Heap is relative to the starting process after forced GC. See the [earlier reader study](../../../design/P9-mapped-history/research.md).
- [Side chat](side.csv) compares `9e46e67f`, immediately before the side editor changes, to the combined trial. Three fresh processes per build exercise paste, undo, repeated close and streamed output. Heap deltas after GC may be negative. A large cumulative allocation is distinct from live memory.
- [Compaction](compaction.csv) records a 120 ms summary during a 180 ms turn, a 260 ms summary during a 100 ms turn and a session that ends early. Each cell has five observations. Times and tokens are scripted. The `final` rows are the paired build. Earlier rows isolate the stabilization change.
- [Socket retention](socket.csv) compares core `a29827d` and `1eafed6` on either side of the large-input change, with 20 samples per build and size. Measure post-GC live bytes before and after clearing the adapter's input cache, then after closing the socket. Verify incremental sends independently.

Local raw logs, exact probes and reporting scripts are under `/tmp/uah-1.24-preview/evidence` on the development machine. Treat this as a temporary convenience. The tables here preserve the comparison without depending on that directory.
