# View of the ledger for the UAH v1.24 runtime

Started 2026-12-16, last updated 2026-12-17. [Ledger](LEDGER.md) owns intent and status. [Execution plan](192-runtime-integration/plan.md) · [Results](192-runtime-integration/results.md) · [Local trial and release handoff](192-runtime-integration/handoff.md).

**Keep uah-core separate.** Put durable session rules, provider behavior and safe tool execution in the library. Keep conversation choices in UAH. The product passed focused checks against the released pins before adopting the local library.

```text
192  UAH v1.24.0                         feat/runtime-1.24
|
+-- [done]   main 1eaf704c + previews 1eafdf389 -> 1eaf9e32
+-- [done]   22 scenarios on each revision + 12 core benchmarks
+-- [done]   Owner approved local Go implementation and performance work
|
+-- [done]   P1 + P4  Added synthetic controls and command costs at 4eab06b9
|
+-- [done]   A  uah-core   193 storage -> 195 recovery -> shell projection
+-- [done]   B  uah-core   194 providers -> retry fixture -> bounded continuation
+-- [done]   UAH           P9, 186, 187, 188, P10 and request bodies
+-- [done]   Review        186 one attempt, 187 separators, 188 pipe failure
|            189 feeds examples into 194 and 195. MCP upgrade stays separate.
|
+-- [done]   192  Measured UAH 1eafb061 + core 1eafc93 + uagent v0.10.0
+-- [done]   192  Current main 1eaf45dd (#18) -> 1eafff50, repeat checks
+-- [done]   192  Matched comparison, local preview and scratch cleanup
+-- [run]    P11  Measure and reduce overhead across concurrent processes
+-- [wait]   Owner tries the paired build
+-- [wait]   Separate publishing approval
`-- [later]  Changed libraries -> exact pins -> repeat gates -> UAH -> packages
```

`[done]` is complete locally on `feat/runtime-1.24`. `[wait]` needs an owner decision, `[next]` is first after approval and `[later]` depends on earlier work. Use `[run]` only for active work.

## Decisions and order

| # | Item | Mark | Waits for |
| --- | --- | --- | --- |
| 192 | [Runtime integration for v1.24](192-runtime-integration/README.md) | `[wait]` | [Owner trial](192-runtime-integration/handoff.md#try-it) and a separate decision on publishing |
| P1, P4 | Workload and command controls | `[done]` | [Synthetic comparisons](192-runtime-integration/results.md#command-cost). P1 live-use calibration remains separate |
| 193, 194, 195 | Core changes | `[done]` | Standalone checks and UAH adoption passed on `1eafc93` |
| P9, 186, 188, P10 | Released pins | `[done]` | Repeated with the integrated runner |
| 187 | Side conversations | `[done]` | P9 followed by UI and engine isolation checks |
| 194 | UAH middleware | `[done]` | Bounded idle input confirmed with 1 and 32 MiB requests |
| 192 | Integration and local trial | `[done]` | Both core selections passed product checks at `2bb6edb3`. Adoption and [recovery across both runners](192-runtime-integration/results.md#correctness-and-review) passed on the local pair |

The [plan](192-runtime-integration/plan.md#parallel-work) records the prerequisites. Core and product work met after the standalone checks. A single independent review plus one focused recheck caught four problems. The ledger items stay open for the owner's decision.

## Many concurrent instances

[P11](LEDGER.md#p11--cost-of-many-concurrent-instances) starts at UAH `1eafe30a` and core `1eafc93`. Use `ledger/P11-many-instances` in `$W/ledger-P11-many-instances` for the process comparison and UAH changes. Reserve `ledger/P11-socket-memory` in `$W/ledger-P11-socket-memory` for a measured core change. Keep the existing preview as a comparison until verification.

## Worktree map

`W` is `~/Projects/Code/uah-worktrees`. The lead has UAH `feat/runtime-1.24` at `$W/runtime-1.24`. Core has the same integration branch name at `$W/core-1.24` from v0.12.0 (`1eaf140`). The table is a historical record. The right column names integration commits in the same repository. All 19 item branches and worktrees were retired after checking ancestry and cleanliness. Detached measurement trees were removed after the final runs. Both integration trees remain for the trial. Preserve unrelated worktrees and the original preview.

| Wave | Track | Repo | Branch | Deliverable | Base | Join |
| --- | --- | --- | --- | --- | --- | --- |
| 0 | Lead | UAH | `ledger/192-fixtures` | [P1](LEDGER.md#p1--calibrate-the-performance-harness-against-real-use) and [P4](LEDGER.md#p4--measure-the-cost-per-command) controls | `1eaf2a65` | `4eab06b9` |
| 1 | A | uah-core | `ledger/193-session-store` | [193](LEDGER.md#193--session-storage-and-checkpoint-replay) One replay and append policy | `1eaf140` | `f5e7751` |
| 1 | B | uah-core | `ledger/194-provider-capabilities` | [194](LEDGER.md#194--provider-and-model-capabilities) Provider behavior and request costs | `1eaf140` | `41f51d7` |
| 1 | C | UAH | `ledger/P9-history-pages` | [P9](LEDGER.md#p9--memory-mapped-history) Bounded browsing | `1eaf2a65` | `9e46e67f` |
| 2 | A | uah-core | `ledger/195-tool-recovery` | [195](LEDGER.md#195--tool-operations-and-recovery) Interrupted work and cancellation | `f5e7751` | `c0aa057` |
| 2 | B | UAH | `ledger/186-compaction-stability` | [186](LEDGER.md#186--background-compaction) Safe background summaries | `4eab06b9` | `e40b0d1f` |
| 2 | C | UAH | `ledger/187-side-isolation` | [187](LEDGER.md#187--in-memory-side-conversations) Ephemeral follow-ups | `9e46e67f` | `2bb6edb3` |
| 3 | Lead | uah-core | `ledger/194-transport-check` | Deterministic retry test | `c0aa057` | `0f04ee0` |
| 3 | Lead | uah-core | `ledger/193-shell-result` | Decode once or skip large output | `c0aa057` | `a29827d` |
| 3 | B | UAH | `ledger/P10-resume-timing` | [P10](LEDGER.md#p10--connections-and-resume-latency) Cold and warm traces | `4eab06b9` | `5318bf9c` |
| 3 | C | UAH | `ledger/188-headless` | [188](LEDGER.md#188--headless-runs) CLI and event contracts | `4eab06b9` | `ed831592` |
| Join | Lead | UAH | `ledger/194-request-bodies` | Compressed requests and compaction trigger | `1eaf16fa` | `2970990f` |
| Join | Lead | UAH | `ledger/192-propagation` | [192](LEDGER.md#192--runtime-integration-for-v124) Adopt core paths and verify the release candidate | `4eab06b9` | `514ffb70` |
| Check | Lead | UAH | `ledger/186-codex-preparation` | Stop a compressed summary after one failed attempt | `514ffb70` | `604c60e9` |
| Check | Lead | UAH | `ledger/187-command-spacing` | Keep pasted Unicode separators in the side panel | `514ffb70` | `afc196a0` |
| Check | Lead | UAH | `ledger/188-pipe-results` | Preserve a completed file result on stdout failure | `514ffb70` | `eb5646b3` |
| Check | Lead | uah-core | `ledger/194-socket-retention` | Measure large WebSocket input retained while idle | `a29827d` | `ddb7437` |
| Check | Lead | UAH | `ledger/194-host-provider` | Reuse the Codex provider name in host wiring and lint | `eb5646b3` | `d1e5ac27` |
| Check | Lead | UAH | `ledger/187-paste-boundary` | Preserve a side-question separator from paste through Enter | `1eaf61c4` | `54292892` |

[189](LEDGER.md#189--mcp-skills-and-plugin-hooks) supplies constraints only. [190](LEDGER.md#190--multiple-logins) and [191](LEDGER.md#191--git-worktrees) stay in the backlog. The worktrees above organize development. They add no product behavior.
