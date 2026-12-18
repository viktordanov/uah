# P20 · Performance baseline for the optimization pass

[Ledger](../LEDGER.md#p20--optimization-pass-after-v1242) · [Script](baseline.sh) · [Parser](parse.py) · [Probes](probes/) · [Samples](baseline-1eaf6ffe.csv)

This baseline records what the v1.24.2 optimization effort left. Each change in this pass is measured against it with the same script, base and candidate interleaved.

1. [Run it](#run-it)
2. [What it measures](#what-it-measures)
3. [Baseline at 1eaf6ffe](#baseline-at-1eaf6ffe)
4. [Limits](#limits)

## Run it

From any checkout, with `go`, `git`, `python3` and `hyperfine` installed, on macOS:

```sh
docs/ledger/P20-baseline/baseline.sh -r 4 -o "$TMPDIR/ab-<topic>" origin/main <candidate>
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

## Limits

- The `commands` sync count is the session log's only (`embedded.SessionSyncs`). uah-core flushes each command's operation files as well, about five F_FULLFSYNCs per command, which no counter reports. Compare turn and tool-span times for that work.
- In a session the fish cost depends on the owner's `config.fish`. With uah's scratch XDG directories, fish read no configuration and cost about 4 ms more than sh per command. The fish row uses the real configuration and therefore changes when it does. This baseline predates fish snapshots and the settle option.
- The fixtures and the fake model are synthetic. Times exclude the model. The perf scenarios take medians of three samples within each round.
- The machine was loaded during this baseline. Turn times vary by about ±15% between rounds under that load; the interleaved A/B method exists for that reason.
