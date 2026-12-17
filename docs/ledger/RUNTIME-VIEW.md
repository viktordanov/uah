# View of the ledger for the UAH v1.24 runtime

[Ledger item 192](LEDGER.md#192--runtime-integration-for-v124) · [Release](https://github.com/viktordanov/uah/releases/tag/v1.24.0) · [Released libraries and application checks](192-runtime-integration/release-checks.md) · [Execution plan](192-runtime-integration/plan.md)

The owner selected the combined build for local main on 17 December 2026. **Keep uah-core separate.** The library owns durable sessions, provider behavior and safe tool execution. UAH owns UI, permissions and conversation policy. The worktree tables record the development history.

```text
192  UAH v1.24.0
|
+-- [done]   Baseline 1eaf9e32, 22 scenarios and 12 core benchmarks
+-- [done]   193 storage -> 195 recovery   +   194 provider defaults
+-- [done]   P9 history -> 187 /btw        +   186 compaction, 188 CLI
+-- [done]   P1, P4 controls and P10 cold and warm resume
+-- [done]   P11 worker lifetime, idle connections and history reader
+-- [done]   P12 core allocations -> P13 replay, P14 idle, P15 streaming
+-- [done]   P16 combined workers and recovery tests on 1eafcd6c
+-- [done]   uah-core v0.13.0 + uagent v0.10.1 -> UAH pins 1eafc1b4
+-- [done]   Local integration on ledger/192-release-124
+-- [done]   189 MCP discovery + 196 supervisor -> uah-core v0.14.0
+-- [done]   UAH v1.24.0, four verified archives and Homebrew
`-- [owner]  Sign and push the staged AUR update
```

## Decisions and order

| Items | Decision | Evidence |
| --- | --- | --- |
| 193–195 | Release shared provider, recovery and storage behavior as uah-core v0.13.0. | [Standalone and embedded recovery](192-runtime-integration/results.md#correctness-and-review) |
| 186–188 | Keep summary preparation opt-in, side chats in memory and headless output deterministic. | [Scripted checks](192-runtime-integration/results.md#conversation-features) |
| P1, P4 | Keep synthetic controls and existing sync policy. Live-use calibration stays separate. | [Command cost](192-runtime-integration/results.md#command-cost) |
| P9, P10 | Bound history pages. Keep connections lazy. | [Browsing](192-runtime-integration/results.md#history) · [Resume](192-runtime-integration/results.md#first-visible-answer) |
| P11, P12 | Release idle input and keep bounded Go buffers. | [Worker costs](../design/P11-many-instances/README.md) · [Allocations](../design/P12-allocations/README.md) |
| P13–P16 | Use the uagent v0.10.1 decoder with the UAH input and rendering changes. | [Concurrent workers](../design/P16-scale/README.md) · [Combined comparison](192-runtime-integration/release-checks.md#from-v1233-to-the-combined-preview) |
| 189, 192, 196 | Pin a single runtime module. Use direct tools by default. | [Release checks](192-runtime-integration/release-checks.md) |

## Many concurrent instances

[P11](../design/P11-many-instances/README.md) incorporated local main through `1eafba9d`. [P12](../design/P12-allocations/README.md) changed only core at runtime. [P13–P16](../design/P16-scale/README.md) started at UAH `1eafd7be` and core `1eafdc1`. P13, P14 and P15 ran independently. The [process test](../../tools/perf/README.md#compare-concurrent-processes) compared builds with one timed group at a time. P16 also corrected repeated instructions in a workspace with two names.

`W` is `~/Projects/Code/uah-worktrees`. The paths below identify former trial and integration locations. Use the commit IDs to reproduce them.

| Work | Local branch and worktree | Selected revision |
| --- | --- | --- |
| Operation recovery | uagent `ledger/P13-replay` at `$W/uagent-P13-replay` | `1eaf01a` with code at `1eaff9c` |
| Idle memory | UAH `ledger/P14-idle` merged locally into P16 | `1eafed16` via `070136d1` |
| Streaming and rendering | UAH `ledger/P15-active` merged locally into P16 | `1eaf7361` via `a23058b9` |
| Combined application | UAH `ledger/P16-scale` at `$W/ledger-P16-scale` | `1eafcd6c` followed by documentation |
| Shared library | uah-core `ledger/P12-allocations` at `$W/core-P12-allocations` | `1eafdc1` |
| Local integration | UAH `ledger/192-release-124` at `$W/ledger-192-release-124` | `1eaf6823` followed by library pins `1eafc1b4` and documentation |

The [process comparison](../design/P16-scale/README.md#try-it) now uses the checked-in harness. The application builds directly from its published dependency with `GOWORK=off`.

## Worktree map

The table records the earlier work on `feat/runtime-1.24` at `$W/runtime-1.24` and `$W/core-1.24`. The last column names the integration commit in each repository. The original 19 item trees were retired before P11. The P11 build used UAH `44636c25`. The next merge changed only a path-dependent test assertion.

| Wave | Track | Repo | Branch | Deliverable | Base | Join |
| --- | --- | --- | --- | --- | --- | --- |
| 0 | Lead | UAH | `ledger/192-fixtures` | [P1](LEDGER.md#p1--calibrate-the-performance-harness-against-real-use) and [P4](192-runtime-integration/results.md#command-cost) controls | `1eaf2a65` | `4eab06b9` |
| 1 | A | uah-core | `ledger/193-session-store` | [193](192-runtime-integration/results.md#standalone-and-transport-measurements) One replay and append policy | `1eaf140` | `f5e7751` |
| 1 | B | uah-core | `ledger/194-provider-capabilities` | [194](192-runtime-integration/results.md#host-side-request-preparation) Provider behavior and request costs | `1eaf140` | `41f51d7` |
| 1 | C | UAH | `ledger/P9-history-pages` | [P9](192-runtime-integration/results.md#history) Bounded browsing | `1eaf2a65` | `9e46e67f` |
| 2 | A | uah-core | `ledger/195-tool-recovery` | [195](192-runtime-integration/results.md#correctness-and-review) Interrupted work and cancellation | `f5e7751` | `c0aa057` |
| 2 | B | UAH | `ledger/186-compaction-stability` | [186](192-runtime-integration/results.md#background-compaction) Safe background summaries | `4eab06b9` | `e40b0d1f` |
| 2 | C | UAH | `ledger/187-side-isolation` | [187](192-runtime-integration/results.md#side-conversations) Ephemeral follow-ups | `9e46e67f` | `2bb6edb3` |
| 3 | Lead | uah-core | `ledger/194-transport-check` | Deterministic retry test | `c0aa057` | `0f04ee0` |
| 3 | Lead | uah-core | `ledger/193-shell-result` | Decode once or skip large output | `c0aa057` | `a29827d` |
| 3 | B | UAH | `ledger/P10-resume-timing` | [P10](192-runtime-integration/results.md#first-visible-answer) Cold and warm traces | `4eab06b9` | `5318bf9c` |
| 3 | C | UAH | `ledger/188-headless` | [188](192-runtime-integration/results.md#headless-scripts) CLI and event contracts | `4eab06b9` | `ed831592` |
| Join | Lead | UAH | `ledger/194-request-bodies` | Compressed requests and compaction trigger | `1eaf16fa` | `2970990f` |
| Join | Lead | UAH | `ledger/192-propagation` | [192](LEDGER.md#192--runtime-integration-for-v124) Adopt core paths and verify the release candidate | `4eab06b9` | `514ffb70` |
| Check | Lead | UAH | `ledger/186-codex-preparation` | Stop a compressed summary after one failed attempt | `514ffb70` | `604c60e9` |
| Check | Lead | UAH | `ledger/187-command-spacing` | Keep pasted Unicode separators in the side panel | `514ffb70` | `afc196a0` |
| Check | Lead | UAH | `ledger/188-pipe-results` | Preserve a completed file result on stdout failure | `514ffb70` | `eb5646b3` |
| Check | Lead | uah-core | `ledger/194-socket-retention` | Measure large WebSocket input retained while idle | `a29827d` | `ddb7437` |
| Check | Lead | UAH | `ledger/194-host-provider` | Reuse the Codex provider name in host wiring and lint | `eb5646b3` | `d1e5ac27` |
| Check | Lead | UAH | `ledger/187-paste-boundary` | Preserve a side-question separator from paste through Enter | `1eaf61c4` | `54292892` |
| P11 | Lead | uah-core | `ledger/P11-socket-memory` | Idle input release with incremental continuation | `1eafc93` | `1aad564` |
| P11 | Lead | UAH | `ledger/P11-many-instances` | Run lifetime, context snapshots, reader and process test | `1eafe30a` | `43fe09e7` |
| P11 | Lead | UAH | `ledger/P11-align-1233` | Merge local v1.23.3 work through `1eafba9d` | `43fe09e7` | `626afc5c` |
| P11 | Lead | UAH | `ledger/P11-perf-server` | Count plain HTTP bytes in the benchmark server | `626afc5c` | `f4f5f5a6` |
| P11 | Lead | UAH | `ledger/P11-startup` | Load Unicode width tables on demand | `f4f5f5a6` | `44636c25` |
| P11 | Lead | UAH | `ledger/P11-editor-wrap` | Check wrapped draft warnings under long temporary paths | `44636c25` | `2418dd19` |

[189](LEDGER.md#189--mcp-skills-and-plugin-hooks) shipped opt-in discovery and connection handling. Plugins and MCP background jobs were excluded. [190](LEDGER.md#190--multiple-logins) and [191](LEDGER.md#191--git-worktrees) stay in the backlog. The worktrees above organize development. They add no product behavior.
