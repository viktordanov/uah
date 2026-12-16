# View of the ledger for the UAH v1.24 runtime

Started 2026-12-16, last updated 2026-12-16. [Ledger](LEDGER.md) owns intent and status. [Execution plan](192-runtime-integration/plan.md) · [Starting measurements and repeat procedure](192-runtime-integration/measurement.md).

**Keep uah-core separate.** Put durable session rules, provider behavior and safe tool execution in the library. Keep conversation choices in UAH. Stabilize the product against today's pins while the library changes, then test both together.

```text
192  UAH v1.24.0                         feat/runtime-1.24
|
+-- [done]   main 1eaf704c + previews 1eafdf389 -> 1eaf9e32
+-- [done]   22 scenarios on each revision + 12 core benchmarks
+-- [wait]   Owner reviews scope before implementation
|
+-- [next]   P1 + P4  Agree on workloads, invariants and cost per command
|
+-- [later]  A  uah-core   193 storage -> 195 tool recovery -> core checks
+-- [later]  B  uah-core   194 providers -> UAH 186 compaction -> P10 timing
+-- [later]  C  UAH         P9 history -> 187 /btw -> 188 headless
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
| 192 | [Runtime integration for v1.24](192-runtime-integration/README.md) | `[wait]` | Owner reviews the scope, work order and review limits. Publishing is a separate decision |
| P1, P4 | Workload and command controls | `[next]` | Lead freezes comparable workloads before edits |
| 193, 194, P9 | Storage, provider behavior and history | `[later]` | Each needs its own reference cases |
| 195, 186, 187 | Recovery, compaction and side conversations | `[later]` | 195 needs 193. 187 follows P9. 186 can use released pins |
| P10, 188 | Resume timing and scripts | `[later]` | Measure before changing pins. Recheck scripts after product changes |
| 192 | Integration and local trial | `[later]` | Both runners pass, adopted changes meet the [acceptance checks](192-runtime-integration/plan.md#integration-and-review-limits) |

This order is proposed. Read A, B and C across the same three waves. Arrows within a track also reserve the worker and keep overlapping edits apart. The [plan](192-runtime-integration/plan.md#parallel-work) names the prerequisites. No track depends on speculative transport or plugin work.

## Worktree map

`W` is `~/Projects/Code/uah-worktrees`. The lead has UAH `feat/runtime-1.24` at `$W/runtime-1.24`. Create the core integration branch of the same name at `$W/core-1.24` from verified `uah-core v0.12.0` when implementation starts. Every row below is **planned**. A branch `ledger/193-session-store` lives at `$W/ledger-193-session-store`, and so on. Branch from the owning repository's integration head at the start of each wave. The optional uagent branch starts at verified v0.10.0. Record the base and accepted commit here as each change lands.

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
