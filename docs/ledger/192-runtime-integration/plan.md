# v1.24 execution plan

[192 in the ledger](../LEDGER.md#192--runtime-integration-for-v124) · [Dependencies and worktrees](../RUNTIME-VIEW.md) · [Starting evidence](measurement.md)

**Keep uah-core independent.** Prove that the standalone runner and UAH can use the same session and provider rules. Stabilize the conversation features in parallel on uah-core v0.12.0 and uagent v0.10.0. Switch one responsibility at a time and remove the superseded code in the same change.

This is a local proposal. The existing previews and `main` meet at `1eaf9e32` on `feat/runtime-1.24`. The next minor after the local v1.23.2 tag is **v1.24.0**. Check upstream again before selecting versions. Implementation, external reviews and publishing are separate from this planning pass.

## Who owns what

| Owner | Owns | Boundary to preserve |
| --- | --- | --- |
| uah-core | Session records, validation, operation transitions, coordinator, model requests and provider transports | Standalone runner must still work without importing UAH. Add a public API only for a demonstrated shared need |
| uagent | Runner invocation, event contracts, run records, locking and guards | Keep v0.10.0 unless a runner contract really changes. Existing consumers must still read old events |
| UAH embedded engine | Runtime wiring, checkpoint selection, fork publication, compaction policy and session-specific resources | Consume core rules. Keep UAH-specific choices explicit and testable |
| UAH product | TUI history and input, side panel, CLI, settings, provider selection, approvals, MCP SDK, skills and hooks | Keep visibility, consent and lifetime decisions close to the user |

Use the [turn trace](../../agents/modules.md) and [state design](../../design/state.md) when assigning edits. File paths below are relative to the named repository. Avoid new generic layers when a function and a fixture suffice. A new capability must name a current caller, a fallback and a test. Keep unrelated code in its existing package.

## Parallel work

The lead owns the integration branches, worktree register, shared files, dependency pins, final diff, ledger and Memoria. Before opening a worktree, record its repository, clean base SHA, branch, owner, paths and success check in the [view](../RUNTIME-VIEW.md). Inspect existing worktrees and branches first. If a name is taken, reconcile its owner and contents. Never repurpose a dirty checkout.

| Wave | A | B | C | Exit |
| --- | --- | --- | --- | --- |
| 0 | Lead freezes samples | Lead checks provider fixtures | Lead records UI and CLI behavior | Same expectations on both runners, initial costs recorded |
| 1 | 193 core storage | 194 core providers | P9 UAH history | Separate accepted diffs or a documented reason to keep the current path |
| 2 | 195 core recovery | 186 UAH compaction | 187 UAH side conversation | Interruptions, late results and memory bounds verified |
| 3 | Lead checks core standalone | P10 UAH timing | 188 UAH headless | Runner parity and product tests green against the old pins |
| Join | Lead integrates and reruns the same checks against the candidate libraries | | | Evidence, local trial and release decision |

- **Dependencies.** 195 consumes the record rules from 193. Core 194 can start independently. On UAH, land P9 before 187 changes history and input handling. 186 and 187 can proceed together under the old pins. Reserve the shared engine wiring for the lead. 188 can prepare CLI tests early. P10 uses the provider cases from 194 and traces the old pins before the switch. No product worker waits for library tags.
- **Concurrency.** At most three active workers, each with a separate branch and nonoverlapping paths. Only one heavy build, test suite or benchmark at a time. Reuse build products, check power before long runs, limit Go to two workers and pause heavy runs on battery. Keep the laptop free for the owner's other session.
- **Join discipline.** Merge each accepted change into its own integration branch with its history intact. Check ancestry, `git merge-tree`, focused tests and the diff against the recorded base first. Resolve shared files centrally, especially `wiring.go`, `tools.go`, config, module files and generated locks. If main moves, take the new delta separately, retest affected paths and keep the original benchmark anchor.

## Wave 0 controls

1. **P1.** Keep all 22 scenarios intact. Add a short typical session, a long session with real compaction boundaries in synthetic input, a fixed interrupted session with outstanding operations and a very large single run. Freeze input hashes, requests, item order, visible rows, final tool results and expected failures before editing the code they exercise. Use disposable homes, the local fake service and real runner paths. No personal sessions.
2. **P4.** Run the same command once and in a burst. Separate sandbox startup, append, sync, tool execution and output recovery. Record wall time, CPU, bytes written and syncs per command. Check before dispatch, on partial writes, after a tool effect and on close. A saved sync never pays for a lost result.
3. **Common oracle.** [Runner parity](../../../internal/engine/embedded/embedded_test.go) checks the result, summarized events and item kinds. Add the stronger comparisons where they belong. Compare serialized records with normalize-only rules for IDs, paths and clocks, exact model input after replay, and stable tool effects. Use [checkpoint request parity](../../../internal/engine/embedded/resume_test.go) and [record encoding](../../../internal/engine/embedded/sessionlog_internal_test.go) as starting points. Keep every failure reproducible at the old pin.

## 193 Session storage

**Question.** How often does the runtime decode or copy the same committed data before the next request? Count work by session, page and operation first. The [profile](profile.txt) makes shell state decoding a good place to start. Measure the transcript renderer separately in P9.

- In core, trace `harness/sessionstore/localfile/{store,state}.go`, operation decoding and coordinator restore. In UAH compare [the embedded writer](../../../internal/engine/embedded/sessionlog.go), [restore](../../../internal/engine/embedded/restore_operations.go) and [fork replay](../../../internal/engine/embedded/fork.go). Verify the current store's existing caches before adding anything.
- First try one read of the validated state for resume, pages and first append. Decode only the operation data required to decide or present the result. Prove equivalence for active, completed and interrupted work. Prefer a shared validator or encoder if the two writers must keep different scheduling. The log remains authoritative. Ignore an invalid checkpoint and replay, preserving the original file.
- UAH's fork currently accumulates encoded output before a write. Test streaming to the existing staging area with bounded buffers, preserving turn links, operation closure, durability and atomic publication. Keep the change in UAH unless both runners need it. Never transfer live work to the child.
- **Accept** only after old logs, imported runs, truncated tails, checkpoint mismatch, rewind, append after resume, concurrent close, interrupted publication and retry all agree with the reference. Exercise `TestLogStore_WritesAsLocalfile`, `TestReplay_AsAppendedOneByOne`, `TestCheckpointRequestEqualsFullReplay` and `TestForkRerun`. Compare both the core benchmark and UAH load and fork. Drop the performance change if its benefit disappears on compacted input and the stress saving has no practical value.

## 194 Provider behavior

Start with the overlapping [embedded provider table](../../../internal/engine/embedded/providers.go) and core `cmd/internal/agentrunner/providers.go`, `harness/llm/adapter.go` and `harness/llm/responsesapi`. Document intentional differences before removing duplication.

1. Capture the effective request for OpenAI, OpenAI Codex, Ollama, OpenRouter and Fireworks. Cover an unknown model and a custom endpoint. Test context and output limits, estimation, effort and service tier, tools and images, streaming, remote versus local compaction, cancellation, usage and unsupported options. Test both successful and rejected combinations. Keep unknowns conservative and surface meaningful errors.
2. Share only proven provider facts or request mechanics. Combine them with the existing [model profile](../../design/model-profile.md) and UAH policy. The menu and CLI should advertise what the resolved model and account can actually send. Keep credentials and UI defaults outside shared capability values.
3. Measure projection, cold and next-request encoding, cache extension, WebSocket frames and fallback separately. Reuse a prefix only if the effective request matches. Invalidate on a changed model, endpoint, account, tool schema, rewind or compaction. Preserve reasoning items, order, usage, errors and cancellation. Avoid retaining a large one-off buffer.
4. **Accept** when captured inputs and results match expectations under both runners, the standalone runner builds, unsupported features have explicit behavior and changed paths have a repeatable saving or remove a duplicated decision. Defer speculative protocol abstractions.

## 195 Tool recovery

Start from core `harness/coordinator` and `harness/operation` plus UAH's [durable dispatch](../../../internal/engine/embedded/restore_operations.go). Audit what already happens at each boundary before changing it. Keep acceptance distinct from successful completion.

| Interruption point | Required result |
| --- | --- |
| Before dispatch | A denied or canceled tool has no side effect |
| Ready at crash, dispatch uncertain | Mark the outcome unknown unless there is reliable evidence. Never start it again just because it looks ready |
| Accepted, result pending | Continue observing a known operation when supported. Never repeat the original call |
| Cancellation races with a late result | Reconcile by operation identity and run. Preserve one outcome and the evidence of what happened |
| After completion, before rendering or checkpoint | Replay the saved result once. A reused model call ID cannot take over a different job |

Use a local side effect counter and scripted interruptions in the real paths. Exercise parallel calls, queue cancellation, stale events, lost acknowledgements, clear, rewind and resume. Preserve approval and sandbox boundaries. Check the log, next model input and UI. Bound goroutines, timers and buffers after cancel. Unknown outcomes stay visible. A cross-process exactly-once guarantee would require cooperation from the tool.

### What this buys for MCP and plugins

Use the [189 study](../189-mcp-upgrade/research.md) as test input. A synchronous tool can return a final answer. A future accepted handle needs stable identity outside any retry of the initial call. Keep server negotiation, polling, visibility, filtering, grouped skill identity and explicit hook consent in UAH. Make no SDK, protocol or plugin-host change just to demonstrate the design. Recheck typed Tasks support in the official Go SDK when 189 starts.

Item 114 recorded **38% longer short tasks** for fully deferred MCP tools (`git show 1eaf0344:docs/ledger.md`). Retain the old `lane/mcpdefer` prototypes as prior evidence. Later compare eager exposure with selective deferral on both short tasks and large catalogs. Include the extra model turn, reliability and total tokens. No JavaScript dependency, Pi compatibility promise, account switching, worktree UX, voice or cloud work in this plan.

## Product tracks on released pins

### P9 Bounded history

The [earlier study](../P9-mapped-history/research.md) cut full replay allocation from 62.62 to 30.92 MiB with borrowed lines. Mapping gave 30.95 MiB and more minor faults. All three kept about 4.4 MiB. That study omits layout, search and the cost of retaining every page as the user scrolls.

1. In `internal/session` start with a 64 KiB borrowed line reader. Decode before refilling, handle oversized records, split UTF-8, EOF without newline and cancellation, and prove no slice survives reuse.
2. In `internal/tui/state` and `internal/tui/bubble` retain the visible pages, one neighbor each side and the live tail. Track selection, expanded groups, search, scroll anchor and pinned prompt by stable identities. Stream search over evicted pages. Invalidate affected pages on append, compaction, import, rewind, fork and repair.
3. **Accept** when the same transcript and jumps survive eviction and backscroll. Compare 1× and 10× traversals with a return to the tail. Require a plateau in retained decoded pages and live heap. Measure cold and warm opens, search and redraw p50/p95, RSS, faults and allocations. Include images, huge records and single long runs.
4. Only if repeated seeks dominate, compare a reusable `ReadAt` buffer with windowed read-only mappings of sealed data. Never map a log that can be truncated. Retire windows on eviction, discard stale indexes and fall back to normal replay. Count mapped pages in the memory budget.

### 186 Background compaction

[The preview](../../../internal/engine/embedded/compact_background.go) stays opt-in via `UAH_BACKGROUND_COMPACTION=on`. At the defaults, prepare from 75% and consider use only at the ordinary 90% threshold. Respect cheaper elision first. Preserve existing exclusions for children, restored checkpoints and PreCompact hooks.

- Hold the response open. Add a prompt, steer, finish parallel tools, then release the summary. Only replace an exact, still-valid prefix. Preserve the tail in order and compare the next request before and after restart.
- Interrupt, clear, rewind, change model, fail preparation, race the normal compactor and close the session. A stale summary cannot overwrite work. The foreground path must still make progress. Check one active preparation, bounded memory and no abandoned worker.
- Compare off and on with identical scripted delays. Count useful versus discarded summaries, extra requests, tokens, foreground stall, context left and peak heap. Retain the opt-in default until latency, quality and wasted usage are understood. Offline trials cannot establish live savings.

### 187 In-memory side conversations

[The panel](../../../internal/tui/bubble/side.go) owns a fixed excerpt of at most 12 KiB and up to six exchanges within 32 KiB. Check the actual request and transient buffers too. The main turn may continue. Follow-ups belong only to the panel. No tools, fork, resume, saved chat or side input in the next main request.

- Use a unique marker in questions, replies and drafts. Check all disposable session, prompt history, cache, index, error and log files, exports, the next request, compacted history and a resumed or forked main session. No marker may escape. No side text reaches a main approval or user question.
- Repeatedly open, follow up, resize and close via Esc or Ctrl+C. Deliver a late answer after closing and reopening. Test empty, oversized and failed responses. Check cancellation releases references and retained heap returns to a steady range. Do not promise zero RSS or provider-side erasure. Explain that the remote model receives the submitted context.

### 188 Headless scripts

Exercise [the CLI](../../../cmd/uah/exec_script_test.go) through real pipes, including exec, review and resumed prompts. Keep leading `-` separate from line-oriented `--stdin`. Check empty, long and mixed pipe input, flags after the dash and premature closure. Verify plain stdout, stderr, `-o`, parseable JSONL events and exit codes independently.

A completed `--goal` produces one final answer on plain stdout and in the output file. Paused, stalled and budget-limited goals exit 1 without a success answer. Confirm cancellation, review continuation and `--subagents off` under the existing tool and depth limits. Existing scripts without new flags retain their behavior.

### P10 Visible resume latency

Use the [connection study](../P10-resume-latency/research.md) to trace open, submit, restore, encode, connect, first request, first streamed text and first painted answer. Separate cold and reused connections, HTTP fallback and simulated slow handshakes. Compare valid and missing checkpoints with a deterministic local endpoint. Report p50/p95 across repeated trials and the number of sends. Opening a transcript alone must stay offline. No speculative model send. Only propose handshake overlap if connection setup dominates. Tie any later reuse to the session, endpoint and login generation.

## Integration and review limits

1. **Keep the reference green.** Land UAH P9, 186, 187, 188 and P10 on the released pins with focused race tests. Run core 193, 194 and 195 standalone before propagation. Resolve any shared-file overlap at the join. Keep a test-only result for a rejected optimization. No speculative code behind a permanent switch.
2. **Exercise both runners.** Build a temporary `go.work` outside the repos with the exact candidate checkouts. Compare UAH on released pins, UAH on candidate core before adoption where compatible, then UAH using the shared implementation. Include the standalone runner at the matching revision. Check the actual selected modules and runner binary. Never commit a workspace file or a local replacement.
3. **Keep uagent conditional.** Prove the existing v0.10.0 event, locking and recording contract first. The nearby checkout was behind the pin at planning time. If needed, verify the v0.10.0 tag at `1eaf7fe3347c0c31319216f0e01b4df4176cfb03` in a fresh tree. Add the smallest compatible bridge and test old and new event fixtures. Skip the branch and release otherwise.
4. **Adopt in UAH.** Move one decision at a time from the embedded copy into the proven core path. Run old log, fork, provider, retry, compaction, side and script fixtures after each switch. Delete redundant code once parity holds. Preserve the previous working pin and a reversible adoption commit. A failed experiment can be left out without losing independent product fixes.
5. **Readability and verification.** The lead reads each diff and reruns the affected checks. Require clear ownership, meaningful names, an understandable failure path and no new cache without a bound and invalidation test. Accept a refactor on evidence of removed duplication with parity. Accept a speed claim only when a representative end-to-end benefit exceeds noise without lost quality. Check against the [agent rules](../AGENT-RULES.md) and [change guide](../../agents/changes.md).
6. **Bounded review proposal.** One independent review of the integrated high-risk changes, focusing on durable effects, stale summaries, privacy, compatibility and cancellation. Allow one focused recheck of material fixes. An advisor may take one of those passes for a specific unresolved decision. No repeated broad reviews per branch. Record evidence for dismissed findings. Stop on unresolved material risk and hold that change. The owner's lean review direction governs the proposed cap. No external review was run for this plan.
7. **Local exit.** Recheck mergeability against current main. Run the [matched suite](measurement.md#matching-final-run) and each new fixture. Keep provisional workspace results separate from shipping results. Provide an isolated local preview with one realistic long run, a side follow-up and a scripted goal. Record residual risks, discarded experiments, tested commits and the owner's decision before publication.

## Release sequence

Follow the [release runbook](../../releasing.md) and [package checklist](../../releasing-packages.md). No publication under this brief. Reconfirm version availability, exact heads and publication scope before pushing anything.

1. Fetch and check every affected repository. Preserve other sessions' work. Release only libraries whose unpublished changes UAH needs, in dependency order. A public feature would suggest **uah-core v0.13.0**, then **uagent v0.11.0** only if it actually needs a feature. Use a patch for fixes alone. If the experiments do not justify a library change, keep its existing pin and proceed with the independently verified UAH work.
2. Check core with `make test check` and `make build`. If uagent changes, build, race-test, lint and run Memoria. For each changed library fast-forward its clean main, push main, wait for the required CI on that SHA, then tag that tested commit. Let core's workflow create its release and verify four runner archives and `SHA256SUMS`. Publish uagent notes only if it changes. Confirm each exact tag through the Go proxy outside any workspace before pinning downstream.
3. With `GOWORK=off`, update only approved pins, tidy and inspect `go.mod` and `go.sum`. No `replace`. Use a fresh clone without sibling repos and `GOFLAGS=-mod=readonly` to build and test. Repeat the matched suite on the exact tags. Compare with the local trial and the starting point. Verify any settings in the guide, reference, README, built-in skill and update notice. Prepare notes since the previous tag, the minor-release title and the measured result with caveats.
4. On the exact UAH candidate run `go build ./...`, `go test -race -count=1 ./...`, golangci-lint v2.15.0 natively and with `GOOS=linux`, `scripts/memoria-pin check`, a merge-tree check and `scripts/package-release.sh`. Follow the runbook's separate home, build cache and TMPDIR requirements for sandbox tests. Verify the unpacked host binary reports `uah version v1.24.0`. Repeat affected checks for any change of head.
5. Fast-forward UAH main, push main alone and wait for CI and Memoria on that SHA, plus agentbench when applicable. Tag only the green commit. Watch Release assets and tag documentation. Verify notes, the four archives by name and every checksum. Audit, upgrade and test Homebrew before publishing the tap. Build the AUR package on minima and leave only `PKGBUILD` and `.SRCINFO` staged for the owner's signed push.
6. Stop a failed gate. Allow one hosted rerun for documented infrastructure failure. Before tagging, fix on a new commit and repeat affected gates under the approved scope. After tagging, never move the tag. Use an approved corrective patch or restore a known-good pin in a new release. Preserve readable user data throughout.

## Cleanup

- The lead records each result, commit, test, before/after measurement and remaining risk in the ledger. Update both views for 186. Keep the release SHAs, workflow IDs, package status, signing handoff and any unpublished work visible. Mark items done only at their actual acceptance point.
- Stop only this job's processes, temporary servers and demo sessions. After they exit, remove job-owned disposable homes, profiles, workspace files, binaries and private build caches no longer needed. Keep shared caches, dependencies, owner history, accepted evidence and requested deliverables.
- Before retiring each worktree, check its recorded path and owner, `git status --short --branch --ignored`, untracked files and `git merge-base --is-ancestor <tip> <integration>` in the right repository. Remove clean merged item trees with `git worktree remove`, then `git branch -d` from the accepting branch. Never force, auto-stash or prune indiscriminately. Keep rejected work with an explicit disposition if ancestry or ownership is uncertain.
- Preserve the original preview, earlier study checkouts, parked experimental branches and any other session's files. Keep integration trees through the local trial. Retire them only after the accepted tips are on their respective mains and evidence is durable. Finish with a worktree and branch inventory, clean-status checks, outstanding owners and a link to the final comparison.
