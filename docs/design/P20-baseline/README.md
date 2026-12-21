# P20 · Performance baseline for the optimization pass

[Ledger](../../ledger/LEDGER.md#p20--optimization-pass-after-v1242) · [Script](baseline.sh) · [Parser](parse.py) · [Probes](probes/) · [Samples](baseline-1eaf6ffe.csv)

The baseline and the paired release run answer different questions. Use the paired rows for release deltas. The saved rewind case isolates full replay with the same visible transcript.

1. [Run it](#run-it)
2. [What it measures](#what-it-measures)
3. [Baseline at 1eaf6ffe](#baseline-at-1eaf6ffe)
4. [Release v1.24.3 compared with the baseline](#release-v1243-compared-with-the-baseline)
5. [Limits](#limits)

## Run it

The shell launch measurements use the real `HOME` and read shell startup files. Use an approved environment. The stub and sessions use scratch homes. To repeat the release comparison on macOS, install `go`, `git`, `python3` and `hyperfine`. Run from a checkout containing this script.

```sh
docs/design/P20-baseline/baseline.sh -r 4 1eaf6ffe 1eaf969f
```

- The script makes a detached worktree for each revision under the output folder, copies the probes in as Go files, builds `uah` from it, and removes the worktrees at the end. The repository itself never contains the probes.
- Each round measures every revision once. Odd rounds go in the given order and even rounds in reverse, so A B, B A, A B, B A. Use an even round count.
- Every row of `results.csv` records the 1-minute load average when the measurement started. `summary.md` lists each metric's median per revision and the load range per revision. Compare two revisions only when their load ranges overlap; otherwise run again.
- `uah exec` talks to a local stub that refuses every request. The stub binds a port the system picks and each run gets its own output folder unless `-o` names one, so concurrent runs never share a stub.
- `-q` skips the fish benchmark and the large fixtures for a quick check. One round takes about one minute, three rounds about three.
- A probe that no longer compiles against a candidate means the candidate changed an API the probe uses. Adapt the probe in the candidate's branch and say so in the result.

uah runs only with scratch homes in the output folder. Two measurements use the real `HOME`, so that a shell reads the owner's startup files as a session's commands do: the shell launches and the fish turn benchmark. They read nothing else from it.

## What it measures

| Group | Probe | What |
| --- | --- | --- |
| `launch` | `BenchmarkBaselineLaunch` | `<shell> -c true` for sh, zsh and fish, plain and through uah's sandbox wrapper (`sandbox.Shell`), with the real `HOME` |
| `commands` | `BenchmarkBaselineCommands` | One turn that runs 1 or 8 `printf` commands through the real engine and sandbox against `fakellm`: the turn, the tool span from the first start to the last finish, and session-log syncs. It runs with `/bin/sh`, then with fish and the real `HOME`. Before the timed turn, the fish run waits up to `BASELINE_SETTLE` (default 5s) for the session's fish snapshot, which uah takes in the background from the first turn, so fish rows show a session in steady state; `snapshot-ready` is the share of turns that had it, and `first-turn-ms` times the untimed first turn. `BASELINE_SETTLE=0` measures a session's first commands instead |
| `perf` `tui/*` | `go run ./tools/perf` with the `tui-rewound` scenario added | Resume in the TUI on the medium (2,000 records) and large (10,000 records, 40 MB) fixtures: first frame, CPU, allocations and peak heap. `rewound-*` adds one saved rewind cut that matches nothing, so the transcript is the same and only paging changes |
| `perf` `status/*` | the `status` scenario | The prompt-cache accounting that `/status` and `/usage` run (`cmd/uah/tui.go`): `store.Load`, then attribution |
| `frame` | `BenchmarkBaselineFrame` | One reduced event plus `render.Screen` and `ProgramStatus` at 120×40. `stream` appends a delta to an answer that starts at 8 KB and grows over 500 frames, with or without a citation mark in each piece. `agents=N` is a clock tick with N running subagents |
| `idle` | `cmd/uah` heap probe | Live heap and RSS of `uah exec --stdin` five seconds after its first request, with `GODEBUG=memprofilerate=1` |
| `subagent` | `TestBaselineSubagentPrefix` | How much of a fresh subagent's first request repeats its parent's request from the start: the part a prefix cache can serve. Tools come first in the prompt, so different tools make it zero. Tokens are estimated as bytes / 4 |
| `review` | `BenchmarkBaselineReviewView` | The auto-reviewer's per-request hook that every run installs, auto-review on or off, on inputs of 300 and 1,500 calls (about 0.2 and 1 MB). A request calls it once when sent; its stored response rebuilds the view once more. A change that skips the hook when auto-review is off should report 0 for that case |
| `startup` | `hyperfine`, `GODEBUG=inittrace=1` | `uah --version`; `uah exec` through its first request to a local endpoint that refuses it; total package init |

## Baseline at 1eaf6ffe

UAH `1eaf6ffe` (origin/main, 18 December 2026) pins uah-core v0.15.2. The run used Go 1.27.5 on an Apple M4 Max (Mac16,6) with macOS 27.4 and fish 4.9.3. It ran three rounds while other agents were building: the 1-minute load average was 6.9–12.2, median 10.0. Values are medians of three; [the samples](baseline-1eaf6ffe.csv) have every row.

| Measure | Value |
| --- | ---: |
| `sh -c true`, plain / sandboxed | 3.4 / 18.9 ms |
| `zsh -c true`, plain / sandboxed | 3.8 / 21.3 ms |
| `fish -c true`, plain / sandboxed, real config | 60.7 / 74.1 ms |
| Turn with 1 command, `/bin/sh`: turn, tool span, log syncs | 108.3 ms, 61.0 ms, 6 |
| Turn with 8 commands, `/bin/sh`: turn, tool span, log syncs | 250.6 ms, 206.6 ms, 27 |
| Turn with 1 command, fish with real config: turn, tool span | 167.4 ms, 126.8 ms |
| Turn with 8 commands, fish with real config: turn, tool span | 305.0 ms, 262.0 ms |
| Resume, large: first frame, CPU, allocated, peak heap | 34.0 ms, 52 ms, 8.6 MB, 10.5 MB |
| Resume, large, one saved rewind: first frame, CPU, allocated, peak heap | 94.4 ms, 146 ms, 35.0 MB, 19.0 MB |
| Resume, medium, plain / one saved rewind: first frame | 34.6 / 33.9 ms |
| Cache accounting for `/status`, medium / large | 18.4 / 88.0 ms, 4.1 / 19.9 MB allocated |
| Streaming frame, plain / cited | 0.119 / 0.531 ms, 32 KB / 4.1 MB allocated |
| Tick frame, 0 / 50 subagents | 0.036 / 0.392 ms, 13 / 276 KB allocated |
| Idle `uah exec`: live heap, heap in use, RSS | 3.78 MiB, 6.45 MiB, 53.3 MiB |
| Fresh subagent: tools child / parent, shared prefix, uncached estimate | 7 / 15, 0 bytes, 7,410 tokens |
| Reviewer hook per request, 300 / 1,500 calls | 0.28 / 1.19 ms, 0.7 / 3.2 MB allocated |
| `uah --version`: wall, peak RSS | 11.4 ms, 28.1 MiB |
| `uah exec` to its first request: wall, CPU | 63.8 ms, 46.5 ms |
| Package init | 6.4 ms |

The 2026-12-18 intermediate flush experiment used a different comparison, four interleaved rounds against `1eaf4c03`. A single command took 83.6 → 57.5 ms in sh and 150.3 → 116.7 ms in fish. Eight took 221.2 → 76.0 ms and 250.6 → 152.9 ms respectively. Sandboxed `sh -c true` took 15.5 → 14.3 ms. Grouping the remaining syncs offered less than 15% further savings and was left out. These figures come from `git show 1eafdb0e:docs/ledger/LEDGER.md` (P20), outside the release CSV. The [state record](../state.md#syncing-the-session-file) explains the accepted durability change.

## Release v1.24.3 compared with the baseline

Four interleaved rounds compared the baseline `1eaf6ffe` (v1.24.2 with `/rename` and code cleanups, uah-core v0.15.2) with the release sources `1eaf969f` (uah-core v0.16.0) on 19 December 2026: `baseline.sh -r 4 1eaf6ffe 1eaf969f`. The run used Go 1.27.5 on an Apple M4 Max (Mac16,6) with macOS 27.4 and fish 4.9.3. The 1-minute load average was 1.22–3.17 for the baseline and 1.68–3.10 for the release. Values are medians of four; [the samples](release-1.24.3.csv) have every row.

| Measure | `1eaf6ffe` | `1eaf969f` |
| --- | ---: | ---: |
| Turn with 1 command, `/bin/sh`: turn, tool span | 78.9 ms, 46.9 ms | 52.4 ms, 27.8 ms |
| Turn with 8 commands, `/bin/sh`: turn, tool span | 204.8 ms, 171.4 ms | 68.8 ms, 43.3 ms |
| Turn with 1 command, fish with real config, after the snapshot: turn, tool span | 137.4 ms, 104.7 ms | 61.2 ms, 34.6 ms |
| Turn with 8 commands, fish with real config, after the snapshot: turn, tool span | 237.7 ms, 204.9 ms | 74.3 ms, 48.4 ms |
| `sh -c true` sandboxed | 15.0 ms | 13.8 ms |
| Streaming frame, plain / cited | 0.107 / 0.523 ms | 0.055 / 0.054 ms |
| Streaming frame, cited: allocated | 4.1 MB | 50 KB |
| Tick frame, 50 subagents: time, allocated | 0.362 ms, 275 KB | 0.322 ms, 109 KB |
| Resume, large, plain / saved rewind: first frame | 33.86 / 81.47 ms | 33.89 / 81.46 ms |
| Resume, medium / large: peak heap | 9.5 / 10.3 MB | 6.9 / 7.1 MB |
| Cache accounting for `/status`, large: time, peak heap | 73.9 ms, 15.7 MB | 74.7 ms, 9.8 MB |
| Idle `uah exec`: live heap, heap in use, RSS | 3.78, 6.42, 53.3 MiB | 2.13, 4.56, 49.9 MiB |
| Fresh subagent: tools child / parent, shared prefix | 7 / 15, 0 bytes | 15 / 15, 38,740 bytes |
| Fresh subagent: cached / uncached estimate | 0 / 7,410 tokens | 9,684 / 630 tokens |
| Reviewer hook per request, 300 / 1,500 calls | 0.25 / 1.08 ms | under 0.001 ms, 48 bytes |
| `uah --version`: wall, peak RSS | 10.4 ms, 28.0 MiB | 8.1 ms, 25.3 MiB |
| `uah exec` to its first request: wall, CPU | 53.4 ms, 42.6 ms | 47.7 ms, 38.8 ms |
| Package init | 5.8 ms | 3.8 ms |

- First frames, `/status` times, allocations and resume CPU changed by less than 4%. Session-log syncs per turn stayed at 6 and 27.
- Fish rows wait for the session's snapshot (`snapshot-ready` was 1 for every release turn and 0 for the baseline, which has none). A session's first turn reads the configuration as before: 38.8 → 38.1 ms for one command.
- The reviewer hook now keeps only the latest request and builds the view when a review reads it or the run ends, so that cost moves to the review and the end of the run.
- Tokens are estimated as bytes / 4. The cached estimate is the shared prefix.
- The `/status` scenario reads a session once. A repeated `/status` now reads only the runs that changed. `BenchmarkCacheStats` in `internal/store` compares both paths in the release build, on one session of 100 runs with 10 turns each: a full load took 168.2 ms and 41.3 MB allocated, a repeat with nothing changed 2.84 ms and 2.0 MB (medians of six, `go test ./internal/store -run '^$' -bench '^BenchmarkCacheStats$' -benchmem -count 6`).

## Limits

- The `commands` sync count is the session log's only (`embedded.SessionSyncs`). The original core v0.15.2 also issued about five full flushes per command for operation files outside this counter. [Core v0.16.0 and the host](../state.md#syncing-the-session-file) changed the macOS sync policy. Compare turn and tool-span times for that work.
- In a session the fish cost depends on the owner's `config.fish`. With uah's scratch XDG directories, fish read no configuration and cost about 4 ms more than sh per command. The fish row uses the real configuration and therefore changes when it does. This baseline predates fish snapshots and the settle option.
- The fixtures and the fake model are synthetic. Times exclude the model. The perf scenarios take medians of three samples within each round.
- The machine was loaded during this baseline. Turn times vary by about ±15% between rounds under that load; the interleaved A/B method exists for that reason.
