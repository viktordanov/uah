# View of the ledger for the UAH v1.24 runtime

Started 2026-12-16, last updated 2026-12-16. [Ledger](LEDGER.md) owns intent and status. [Execution plan](192-runtime-integration/plan.md) · [Starting measurements and repeat procedure](192-runtime-integration/measurement.md).

**Keep uah-core separate.** Put durable session rules, provider behavior and safe tool execution in the library. Keep conversation choices in UAH. Stabilize the product against today's pins while the library changes, then test both together.

```text
192  UAH v1.24.0                         feat/runtime-1.24
|
+-- [done]   main 1eaf704c + previews 1eafdf389 -> 1eaf9e32
+-- [done]   22 scenarios on each revision + 12 core benchmarks
+-- [done]   Owner approved local Go implementation and performance work
|
+-- [done]   P1 + P4  Added synthetic controls and command costs at 4eab06b9
|
+-- [run]    A  uah-core   193 storage f5e7751 -> 195 recovery -> core checks
+-- [run]    B  uah-core   194 providers 41f51d7 -> P10 timing
+-- [run]    C  UAH         P9 history -> 187 /btw
+-- [run]    UAH            186 compaction -> 188 headless
|            189 feeds examples into 194 and 195. MCP upgrade stays separate.
|
+-- [later]  192  Check standalone core + runner + UAH against local candidates
|                 Change uagent only if its public boundary needs to move
+-- [later]  Repeat measurements, review the combined change, try locally
+-- [wait]   Separate publishing approval
`-- [later]  Changed libraries -> exact pins -> repeat gates -> UAH -> packages
```

`[done]` is complete locally on `feat/runtime-1.24`. `[wait]` needs an owner decision, `[next]` is first after approval and `[later]` depends on earlier work. Use `[run]` only for active work.

## Decisions and order

| # | Item | Mark | Waits for |
| --- | --- | --- | --- |
| 192 | [Runtime integration for v1.24](192-runtime-integration/README.md) | `[run]` | Local implementation approved. Publishing is a separate decision |
| P1, P4 | Workload and command controls | `[run]` | Compare ordinary and compacted workloads and the cost per command |
| 193, 194, P9 | Storage, provider behavior and history | `[run]` | Keep the measured controls and test old behavior before changes |
| 195, 186 | Recovery and compaction | `[run]` | Recovery starts at `f5e7751`. UAH compaction uses released pins |
| 187 | Side conversations | `[later]` | Wait for P9 before editing history and input |
| P10, 188 | Resume timing and scripts | `[run]` | Measure before changing pins. Recheck scripts after product changes |
| 192 | Integration and local trial | `[later]` | Both runners pass, adopted changes meet the [acceptance checks](192-runtime-integration/plan.md#integration-and-review-limits) |

The lead handles 195 and the shared engine joins. Independent product checks can start as soon as the relevant core work or test fixtures land. The [plan](192-runtime-integration/plan.md#parallel-work) names the prerequisites. No track depends on speculative transport or plugin work.

## Worktree map

`W` is `~/Projects/Code/uah-worktrees`. The lead has UAH `feat/runtime-1.24` at `$W/runtime-1.24`. Core has the same integration branch name at `$W/core-1.24` from v0.12.0 (`1eaf140`). Waves 0 and 1 started at UAH `1eaf2a65` and core `1eaf140`. UAH 186, 188, P10 and 192 propagation start at `4eab06b9`. Core 195 starts at `f5e7751`. A branch `ledger/193-session-store` lives at `$W/ledger-193-session-store`, and so on. Branch from the owning repository's integration head at the start of each wave. The optional uagent branch starts at verified v0.10.0. Record the base and accepted commit here as each change lands.

| Wave | Track | Repo | Branch | Deliverable |
| --- | --- | --- | --- | --- |
| 0 | Lead | UAH | `ledger/192-fixtures` | [P1](LEDGER.md#p1--calibrate-the-performance-harness-against-real-use) and [P4](LEDGER.md#p4--measure-the-cost-per-command) controls |
| 1 | A | uah-core | `ledger/193-session-store` | [193](LEDGER.md#193--session-storage-and-checkpoint-replay) One replay and append policy |
| 1 | B | uah-core | `ledger/194-provider-capabilities` | [194](LEDGER.md#194--provider-and-model-capabilities) Provider behavior and request costs |
| 1 | C | UAH | `ledger/P9-history-pages` | [P9](LEDGER.md#p9--memory-mapped-history) Bounded browsing |
| 2 | A | uah-core | `ledger/195-tool-recovery` | [195](LEDGER.md#195--tool-operations-and-recovery) Interrupted work and cancellation |
| 2 | B | UAH | `ledger/186-compaction-stability` | [186](LEDGER.md#186--background-compaction) Safe background summaries |
| 2 | C | UAH | `ledger/187-side-stability` | [187](LEDGER.md#187--in-memory-side-conversations) Ephemeral follow-ups |
| 3 | A | uah-core | `feat/runtime-1.24` | Lead checks the combined library and standalone runner |
| 3 | B | UAH | `ledger/P10-resume-timing` | [P10](LEDGER.md#p10--connections-and-resume-latency) Cold and warm traces |
| 3 | C | UAH | `ledger/188-headless-stability` | [188](LEDGER.md#188--headless-runs) CLI and event contracts |
| Join | Lead | uagent | `ledger/192-runner-bridge` | Only if a runner change is demonstrated |
| Join | Lead | UAH | `ledger/192-propagation` | [192](LEDGER.md#192--runtime-integration-for-v124) Adopt core paths and verify the release candidate |

[189](LEDGER.md#189--mcp-skills-and-plugin-hooks) supplies constraints only. [190](LEDGER.md#190--multiple-logins) and [191](LEDGER.md#191--git-worktrees) stay in the backlog. The worktrees above organize development. They add no product behavior.
