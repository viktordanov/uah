# uah ledger

Read this on `main`. [Decisions](../design/model.md) explain the constraints. [Bugs](BUGS.md) lists smaller fixes and external reports. [Local rules](AGENT-RULES.md) cover worktrees and verification. Use `ctx cat @me/skills/ledger` for the shared workflow.

## Open

| # | Item | Status | Next |
|---|---|---|---|
| P1 | Calibrate the performance harness against real use | ready | Agent: define the offline launch-to-prompt control before seeking live calibration. |
| P7 | An agent-level harness and improvement loop | ready | Agent: replay one saved variant through a single-change decision loop. |
| P8 | An open-source benchmark subset for harness comparisons | ready | Agent: compare public suites against the P7 harness and Harbor. |
| P20 | Optimization pass after v1.24.2 | ready | Agent: isolate saved rewinds against full replay on the matched large fixture. |
| 116 | A new name for uah | settling | Owner: deferred. Reopen only when you want to choose a name. |
| 128 | Go test result cache in GitHub Actions | ready | Agent: measure repeat CI runs after 182 before changing cache policy. |
| 134 | Sandbox path and symlink review | ready | Agent: recover the latest scoped review and Linux check evidence for 133. |
| 168 | Audio input | ready | Agent: separate catalog support from usable file input. Keep voice out of scope. |
| 190 | Multiple logins | ready | Agent: trace identity ownership through resume and compare explicit profile choices. |
| 191 | Git worktrees | ready | Agent: map a detached checkout and a dirty handoff through session trust. |
| 198 | Refresh MCP access after login | ready for review | Agent: ship with the verified patch after 204. |
| 199 | Stop quadratic usage logs | ready for review | Agent: integrate the tested runtime pin with 204 and verify the UAH release. |
| 200 | Tune the default prompt and terminal visuals | ready for review | Agent: ship with the verified patch after 204. |
| 201 | Reclaim historical usage space | ready for review | Agent: ship with 199 and the verified patch after 204. |
| 202 | Evaluate agent delegation | ready for review | Owner: choose whether to start with [unfinished worker reports](202-agent-delegation/research.md#experiments-in-priority-order) or a larger team trial. |
| 203 | Study lossless compression for idle sessions | ready for review | Owner: decide whether to build the [shared reader and restore path](203-idle-compression/foreground.md#reading-an-old-chat) before any writer. |
| 204 | Group worktree notices and context updates | in progress | Owner: approve the pre-tag rewind display fix. UAH v1.24.4 is on hold. |

## Views

### V01 · Review batch for 21 December

Intent: Temporary group for reviewing the local changes and studies together and considering the idle-session compression proposal.

- 199 · Stop quadratic usage logs · ready for review
- 201 · Reclaim historical usage space · ready for review
- 198 · Refresh MCP access after login · ready for review
- 200 · Tune the default prompt and terminal visuals · ready for review
- 202 · Evaluate agent delegation · ready for review
- 203 · Study lossless compression for idle sessions · ready for review
- 204 · Group worktree notices and context updates · in progress

## Direction

The [project model](../design/model.md) owns direction and open choices. Uah keeps product policy separate from the shared Go runtime (93, 196), models differences centrally (165) and optimizes for many simultaneous sessions. Use the [performance evidence](../design/performance.md) to choose the comparison.

## Later

These are parked choices. The owner decides when to promote one.

- Compare a small model choosing per-turn effort against adaptive effort, including latency and cost (P7).
- Replace default Codex instruction and skill sharing with a one-time `uah import codex` and `codex_home = true` for continued sharing.
- Consider a history rewrite with generic names, a backup and moved tags (2026-09-29). No rewrite or tag movement is authorized.
- Revisit API-key reviewer model selection and restarting the reviewer at 100,000 tokens (122).
- Consider denial feedback and a session approval cache. The [hook allow](../../internal/approval/README.md) currently wins over `approval_policy = "never"`. Should that order change?
- [MCP](../design/mcp.md) subscriptions and template mentions remain options. Grouped skills remain research. The owner excluded plugins and MCP background jobs from 189.
- Consider compacting with the old model before switching to a smaller window, and Claude Code’s Compact Instructions.
- Explore `/config key=value`, search and more rows for network access and the reviewer.
- Pi study (2026-10-03) retained OpenTelemetry export and `statusLine`. Side conversations shipped as 187.
- Decide whether to retire [legacy environment warnings](../../internal/home/home.go) for `UAGENT_CONFIG` and `UAGENT_STATE_DIR`. The public repository description still names unreal-agent (checked 2026-12-20).
- [Issue #13](https://github.com/viktordanov/uah/issues/13) proposes a confirmed interactive file editor returning status only. Ctrl+G edits a draft. [Issue #24](https://github.com/viktordanov/uah/issues/24) has [draft #25](https://github.com/viktordanov/uah/pull/25) for SIXEL file peek. At `bb7e8c5c` tests and lint passed, [Memoria failed](https://github.com/viktordanov/uah/actions/runs/50494682861/job/155804757927). No adoption decision.
- Protect [parked branches](#parked-work) until the owner decides otherwise.

## Items

### P1 · Calibrate the performance harness against real use

**Intent.** Calibrate the [harness](../../tools/perf/README.md) with regular real-session samples of startup, long-session memory and realistic compaction. Large synthetic requests can reach 20 MB where a compacted request might be near 1 MB.

**Done when.**
- [x] A compacted fixture can be measured with its checkpoint and by full replay.
- [ ] Launch to a usable prompt includes login, model listing and MCP connection timing.
- [ ] Repeated real-session samples show how request size and memory evolve across compactions.

**Progress.**
- 2026-12-16 · `4eab06b9` added [controls](../../tools/perf/perf/runtime_internal_test.go). [Matched first requests](../design/192-runtime-integration/results.md#isolating-fork-and-resume-work) took 41.8 ms with a checkpoint and 149.0 ms without.
- 2026-12-20 · [P10](../design/192-runtime-integration/results.md#first-visible-answer) used loopback. Live startup is missing. [`-real`](../../tools/perf/README.md) exists but recurring calibration is unverified. Separate approval is required for private inputs.

### P7 · An agent-level harness and improvement loop

**Intent.** Compare `uah exec` and `codex exec` on matched tasks with the same model and effort. An analysis agent should propose one flag-controlled change at a time. Keep a faster or cheaper result only if pass rate holds.

**Done when.**
- [x] Repeated, same-model task results include pass/fail, time and token measurements with a timeline and critical path.
- [ ] The loop proposes one isolated change, compares it with a control and records a keep or discard decision that protects pass rate.

**Progress.**
- 2026-10-01 · The initial 35 tasks and timeline (`1eaf330f`, `1eafe446`) grew to 40 tasks with follow-ups, compactions and logs (`1eaf62f1`).
- 2026-10-02 · [Experiments](../design/agent-tuning.md) covered 90–92, 94 and 106. Owner approved “Full harness and loop” for this effort.
- 2026-12-20 · [Saved comparison](../../tools/agentbench/history/2026-10-02-big-35x10.jsonl) contains 35 tasks × 10 repetitions in each of five arms. [Timeline](../../tools/agentbench/bench/timeline.go) and [variants](../../tools/agentbench/README.md#variants) exist. The suite now has 57 definitions. The decision loop is missing.

### P8 · An open-source benchmark subset for harness comparisons

**Intent.** Select a small, diverse, credible public subset for comparing agent quality, including review. Consider Terminal-Bench, SWE-bench Verified, successors and multilingual suites.

**Done when.**
- [ ] A comparison explains the selection and identifies cases reproducible by both harnesses.
- [ ] The subset runs for uah and Codex through agentbench or Harbor with comparable pass/fail results.

**Progress.**
- 2026-12-20 · Proposed in `1eaffac1`. No selection or adapter found in the [task suite](../../tools/agentbench/README.md#tasks). P7’s harness is usable without its planned loop. Follow-up prompts there are uah-only.

### P20 · Optimization pass after v1.24.2

**Intent.** Reduce structural command, storage and history costs across many sessions. Use one fixed control and interleaved candidate runs. Preserve recovery.

**Done when.**
- [x] Matched command turns demonstrate the gains after changing flushes and reusing fish setup.
- [ ] A saved cut retains paging on long histories and yields the same visible rows as full replay.
- [ ] Repeated opens avoid redundant full replays, with paired first-frame, CPU and allocation samples and the same restored state.

**Progress.**
- 2026-12-18 · [Baseline and probes](../design/P20-baseline/README.md) at `1eaf6ffe`, core v0.15.2. The owner accepted the revised [durability boundary](../design/state.md#syncing-the-session-file).
- 2026-12-19 · [v1.24.3](../releases.md#release-v1243) ships the command, subagent, reviewer, status, rendering and SQLite changes with core v0.16.0.
- 2026-12-20 · Recomputed [four paired rounds](../design/P20-baseline/release-1.24.3.csv). Eight sh commands 204.8 → 68.8 ms, warm fish 237.7 → 74.3 ms. [RecentRuns](../../internal/session/pages.go) still falls back on cuts (81.46 vs 33.89 ms). Repeat-replay savings unverified. Compare [page boundaries](../../internal/tui/bubble/rewindpages_internal_test.go) before timing.

### 116 · A new name for uah

**Intent.** Distance the benchmark-driven harness from Unreal Agent. The owner deferred renaming on 2026-10-03.

**Questions.**
- [?] If reopened, which name should replace uah?

**Done when.**
- [ ] The owner selects a replacement name and the decision is recorded.

**Progress.**
- 2026-12-20 · [Module](../../go.mod) and [command](../../cmd/uah/main.go) still use uah. No replacement selected. Keep the name in place.

### 128 · Go test result cache in GitHub Actions

**Intent.** Reuse results for unchanged packages if worthwhile, without hiding changed inputs, flakes or race failures.

**Done when.**
- [ ] A repeat-run comparison quantifies saved test time versus cache transfer and invalidation costs.
- [ ] If viable, unchanged packages reuse results while modified inputs rerun tests. Otherwise record the evidence for retaining uncached tests.

**Progress.**
- 2026-10-04 · Proposal only. Compare per-job, ref-scoped GOCACHE restore keys, trimming and input mtimes against setup-go. Saving on a `go.sum` miss alone can leave a hit without new test results.
- 2026-12-20 · 182 isolated tests (`2a3ce8c0`). [CI](../../.github/workflows/ci.yml) still uses setup-go. [Agentbench’s build cache](../../.github/workflows/agentbench.yml) is separate. Repeat hits and net benefit unverified.

### 134 · Sandbox path and symlink review

**Intent.** After seven review rounds on 133, obtain a clean scoped result covering alternate path spellings, unlistable directories, symlink targets and Linux bind ordering.

**Done when.**
- [ ] A clean review of the affected sandbox and patch paths is tied to a revision.
- [ ] A required bubblewrap run passes on that revision and the large temporary directory cost is recorded.

**Progress.**
- 2026-10-04 · 133 shipped in v1.9.1 (`ff0e71e2`) with `sandbox.Canonical` after rounds of 5, 4, 3, 2, 2, 6 and 4 findings. Prior `CanWrite` timing was about 2 ms for 8,700 entries.
- 2026-12-20 · [Path tests](../../internal/sandbox/spell_test.go), [patch tests](../../internal/patch/targets_test.go) and the [required Linux job](../../.github/workflows/ci.yml) exist. No matching clean review and timing record located. Verification outstanding.

### 168 · Audio input

**Intent.** Explore audio as an input to uah. The original options were a file or microphone. Voice and cloud work were excluded from the runtime effort.

**Done when.**
- [ ] A comparison with Codex distinguishes accepted input from catalog metadata and explains what a file or microphone would require.
- [ ] The record gives an observable example of the selected input or explains a decision to defer.

**Progress.**
- 2026-12-20 · [Astra evidence](../design/gpt-6-3.md#open-audio-input) is catalog-only. No audio ingestion found on main. File or microphone remains undecided.

### 190 · Multiple logins

**Intent.** Explore explicit account selection without changing who receives existing history. Compare named profiles that pin an open session to one identity.

**Done when.**
- [ ] A two-account trace identifies whose credentials, limits, sockets and continuation each new and resumed session uses.
- [ ] The proposed switch shows how existing history stays put until the user consents to a different recipient.

**Progress.**
- 2026-12-20 · [Login source](../../internal/engine/codexauth/login.go) and [P10 routing study](../design/P10-resume-latency/research.md) explain the current path. Named profiles and an isolation demonstration are missing. Use synthetic identities.

### 191 · Git worktrees

**Intent.** Explore visibility, branching and moving an idle conversation. Preserve its original workspace, history and trust. Avoid automatic stashing, deletion or permission transfer.

**Done when.**
- [ ] A footer and picker example distinguishes the root, branch and detached HEAD across two trees.
- [ ] A clean sibling branch and an idle handoff show the dirty-file, running-tool and trust choices before anything moves.

**Progress.**
- 2026-12-20 · [Workspace grants](../../internal/session/grants.go) recheck access on resume. The proposed display and handoff remain unbuilt. This is separate from the development worktree rules.

### 198 · Refresh MCP access after login

**Intent.** Find and fix any gaps that keep an open uah session from using MCP after the user signs in again. Avoid requiring a uah restart.

**Done when.**
- [x] A repeatable test shows when the open session sees the new login and can call a tool. The study explains any stale state and recommends how to refresh it.
- [x] A regression test covers any confirmed gap and the same session can use the tool after login.

**Progress.**
- 2026-12-21 · [Codex study and reproduction](198-mcp-reauth/research.md). A fresh call to an offered tool could return a stale login error. First-time tools already joined on the next prompt. Keep one catalog per run.
- 2026-12-21 · Uah only, six MCP source files and one panel hint. Based on `1eaf333b`. `1eafb7cd` rechecks login on a fresh request and handles a challenge during renewal. Failed calls stay failed. Approvals still apply.
- 2026-12-21 · Reproduced all three timing findings from two scoped `uah review` passes. `1eaf4b62` handles stalled refresh and late rejection. `1eaf0c5b` keeps the local save and login comparison consistent.
- 2026-12-21 · At `1eaf0c5b` the focused race suite passed 20 times. Build, full race suite (60 packages), macOS and Linux lint and Memoria passed. Loopback OAuth and temporary stores only. No live provider or system keyring test.
- 2026-12-22 · V01 round 1. Owner approved `1eaf0c5b` for new calls after MCP login. Only `memoria.lock` conflicted in the trial merge.
- 2026-12-22 · Merged `ledger/198-mcp-reauth` on local main at `1eafd0d3`. The next request can use an external login. Rejected calls stay failed. Checked the login hint and corrected the TUI result handler reference.
- 2026-12-22 · Owner approved v1.24.4. The merged MCP fix passed the combined race suite at `1eaf9fd0`.

### 199 · Stop quadratic usage logs

**Intent.** Fix [#26](https://github.com/viktordanov/uah/issues/26). Stop writing the whole context’s per-item usage on every turn. Leave the implementation for the owner’s morning merge.

**Done when.**
- [x] With the same growing context, doubling turns roughly doubles the bytes in both new session and event logs.
- [x] Old histories resume and [tool estimates](../../internal/compaction/estimate.go) and token totals survive in new runs.

**Progress.**
- 2026-12-21 · The reporter measured 349 MB of raw usage in a 367.5 MB history and 346 MB more in events. [Core v0.16.0](https://github.com/viktordanov/uah-core/blob/v0.16.0/harness/llm/responsesapi/response.go#L28) carries `attribution.items`. Keep `attribution.request_fields.tools.input_tokens` for [resume](../../internal/engine/embedded/resume.go) and [compaction](../../internal/engine/embedded/compact.go). Operation capture retention is separate.
- 2026-12-21 · Core `1eaf14fd` off `1eafb929` filters only new records. `TestRunOmitsPerItemAttributionFromSessionAndEvents` failed on both logs before and passes now. Direct responses retain the map.
- 2026-12-21 · Loopback Codex, four more synthetic items per turn, 64 → 128 turns. UAH session plus events grew 3.51 → 13.60 MB before and 165 → 325 kB after. Each log grew 1.97× after. Standalone logs grew 2.00× each.
- 2026-12-21 · At 2,367 synthetic items, raw usage fell from 476,095 to 318 bytes per log entry. Both hosts resumed old histories with byte-identical prefixes. [Tool counts](../../internal/compaction/estimate_test.go) stayed at 217 on all 778 responses in both logs.
- 2026-12-21 · Passed core `make test check build`, replay, scoped `uah review`, UAH `1eafde55` build, full race suite and both lints. Let Go discover the temporary `go.work` in the test checkout. Exporting `GOWORK` broke two sandbox fixtures. After core release, update [the pin](../../go.mod) and repeat host checks.
- 2026-12-22 · V01 round 1. Owner approved core `1eaf14fd` for new writes. A trial merge with core main was clean. Integration, publishing, the UAH pin and host checks remain separate.
- 2026-12-22 · Fast-forwarded `uah-core/main` to `1eaf14fd` from `ledger/199-usage-logs`. Core race tests, vet, formatting and both builds passed. UAH `1eaf26ad` built and passed 60 race-tested packages with v0.16.0 and local core. For a combined run, use `go mod edit -replace=github.com/viktordanov/uah-core=../core` only in a disposable copy outside `/tmp`. A parent `go.work` hid three nested service modules in `TestTasksValid`. UAH still pins v0.16.0.
- 2026-12-22 · Published [core v0.16.1](https://github.com/viktordanov/uah-core/releases/tag/v0.16.1) at `1eaf14fd` after CI. All four checksums and the public Go proxy matched. UAH pin `1eaf5f9e` built and passed 60 packages in a fresh clone. Combined race suite passed at `1eaf9fd0`.

### 200 · Tune the default prompt and terminal visuals

**Intent.** Relax the default prompt’s ASCII-only rule. Respect the user’s visualization preferences in skills and project instructions. Compare with current Codex prompts and identify tuning opportunities while retaining UAH’s custom behavior.

**Done when.**
- [x] The default prompt allows Unicode box drawing and honors visualization preferences from both sources.
- [x] Plain ASCII remains available when the user requests it or the display needs it.
- [x] A pinned comparison separates upstream changes from UAH requirements and recommends what to tune.

**Progress.**
- 2026-12-21 · Local `1eaffb56` off `1eafeb98`. The user’s request takes priority over skill and project preferences. The compact terminal default allows Unicode and ASCII.
- 2026-12-21 · [Pinned comparison](200-prompt/research.md) through Codex 0.179.0 and main. Keep UAH’s tool and skill rules. Test quiet waits, final disclosures and recovery after partial failure separately. External messaging policy stayed unchanged.
- 2026-12-21 · Verified exact prompt reconstruction, the assembled request and both tree styles at three widths. Build, full race suite, both lints, Memoria and scoped `uah review` passed. Live model compliance remains untested.
- 2026-12-22 · V01 round 1. Owner approved `1eaffb56` and the comparison. Only `memoria.lock` conflicted in the trial merge. Broader prompt changes remain separate.
- 2026-12-22 · Merged `ledger/200-prompt` on local main at `1eaf26ad`. Confirmed nine prompt hunks, the local manifest digest and the skill and project preference tests. The upstream base is unchanged.
- 2026-12-22 · Owner approved v1.24.4. The merged visualization preferences passed the combined race suite at `1eaf9fd0`.

### 201 · Reclaim historical usage space

**Intent.** Extend `uah sessions prune` to reclaim space from repeated per-item usage in old histories. Keep the conversation and its statistics intact. Item 199 only changes future writes.

**Done when.**
- [x] The default preview measures reclaimable bytes in session and event logs without rewriting either.
- [x] Explicit cleanup skips active or unsafe histories, retains other fields and reclaims nothing on a second pass.
- [x] Statistics, tool estimates, transcripts, resume and fork still work after cleanup.

**Progress.**
- 2026-12-21 · The [199 trial](199-usage-logs/legacy.md) led to `1eaf6100` off `1eafeb98`. Preview `uah sessions prune --usage-items --bytes`. Only `--delete` rewrites logs.
- 2026-12-21 · [Offline checks and fixture](201-usage-prune/verification.md). Preserved statistics, summaries and command counts after compact, fork and resume. Removed 371,902,186 bytes from two synthetic logs, zero on retry. Personal data untouched.
- 2026-12-21 · Two scoped reviews found three issues. `1eafc46c` guards unleased directory aliases and recovers interrupted copies. `1eaf6100` supports long IDs. All three failed before and pass now. Build, full race suite, both lints, Memoria and focused checks with core `1eaf14fd` passed.
- 2026-12-22 · V01 round 1. Owner approved `1eaf6100` for explicit historical cleanup. Only `memoria.lock` conflicted in the trial merge. No user history was changed.
- 2026-12-22 · Merged `ledger/201-usage-prune` on local main at `1eaf4d28`. UAH `1eaf26ad` passed full race tests and macOS and Linux lint with both core versions (199). All 45 Memoria checks passed in a clean checkout. No user history was rewritten. Two earlier runs each failed a cache assertion (`TestPruneCachesExecutableHit` and `TestPruneCachesSidecarWriteDuringRemoval/child_lock`). Both passed 100 repeats and eight group runs each on main before the merge and on the combined tree. Cause unverified.
- 2026-12-22 · Owner approved v1.24.4. At `1eaf9fd0` the [synthetic trial](201-usage-prune/verification.md#reproduce) again removed 371,902,186 bytes, then zero. The oversized file retained its identity. The 1,200-run case also passed.

### 202 · Evaluate agent delegation

**Intent.** Check how effectively UAH delegates today. Study Claude Code subagents and agent teams for ways to improve efficiency. Research only.

**Done when.**
- [x] Evidence distinguishes how UAH currently delegates and coordinates from what its tools allow.
- [x] A sourced comparison identifies when Claude Code’s team model helps and what it costs.
- [x] The study ranks practical improvements and explains how to measure them.
- [x] The Fable 5.2 follow-up checks the shared SQL claims against the source and defines how to compare shared tasks with parent assignments at UAH scale.
- [x] Practical tests exercise subagents on fixed and changing work, check the answers and record coordination costs, failures and which comparisons remain unverified.
- [x] (agent proposal) A comparison distinguishes a team discovering and revising its own plan from executing supplied steps. Record actual behavior, outcome checks, resource use and limits.

**Progress.**
- 2026-12-21 · GPT-6.3 Astra max [compared UAH, Claude Code teams and Codex](202-agent-delegation/research.md) against [earlier work](../design/subagents.md). The historical four-worker case matched solo correctness at 3.3× median estimated cost. Current-model outcomes remain unmeasured.
- 2026-12-21 · [Scripted check](202-agent-delegation/research202_test.go.txt) at `1eaf4bd7`. Ten early headless exits reported success with a worker still running. All ten controls waited and received the result. The script cannot measure frequency in live use.
- 2026-12-21 · Keep parent-led assignments and existing authorization. Test clear reporting of unfinished work first. Measure coordination delays before adding direct messages or shared claims. Research only.
- 2026-12-21 · For a second pass, check the [shared database proposal](https://x.com/vinrambone/status/2135054329060966471) against [Anthropic’s experiment](https://claude.dev/blog/safely-scaling-multi-agent-teams-with-fable-5-2/). Evaluate duplicate work and coordination cost. Keep the full review with the owner.
- 2026-12-21 · GPT-6.3 Astra max [checked Fable’s five tables](202-agent-delegation/research.md#what-the-fable-run-shows). Fixed assignments had follow-ups in 1/24 runs. [Six concurrent clients](202-agent-delegation/research.md#when-six-workers-see-the-same-task) claimed six different tasks in one step. Test reliable handoff first (small). Shared claims for changing work need a separate trial.
- 2026-12-21 · The owner authorized practical subagent trials before the full review. Compare the parent, peer and claim approaches in disposable fixtures. Distinguish built-in behavior from experimental helpers and live runs from simulations.
- 2026-12-21 · Astra max tested [28 live teams at medium effort](202-agent-delegation/pilot.md). All 84 workers reported. Each of 148 checks ran once. On changing work, claims with automatic inputs beat parent relays. With equal input delivery a fixed owner won both extra pairs, using 15 vs 19 requests. Keep parent-led assignments and test unfinished-worker reporting first. No runtime change.
- 2026-12-22 · The owner asked about teams that discover and revise the work within clear bounds. The first pilot supplied the division of labor and all possible follow-ups. Revisit that premise while keeping its evidence separate.
- 2026-12-22 · GPT-6.3 Astra max ran [eight two-worker teams at medium effort](202-agent-delegation/autonomy.md). All 16 predictions matched executable fixtures. After six lead-directed runs, two pairs chose their own roles while the deployment changed. One peer explicitly accepted the split. All four workers read every file. Neither pair negotiated a handoff after the change. The shared notes were experimental. Speed gains remain unverified.
- 2026-12-22 · V01 round 1. The owner asked for a verdict. Recommend a shared goal with one accountable lead, reliable headless completion first and a larger comparison before adding a queue. No follow-up chosen.

### 203 · Study lossless compression for idle sessions

**Intent.** Save disk space without deleting old context. Consider [agent-compress](https://github.com/CryogenicPlanet/agent-compress) as a reference. Compress sessions on disk gradually in periodic batches once they have been idle for more than seven days. Restore them on demand when they wake up.

**Done when.**

- [x] The study shows how to limit periodic work to sessions idle for more than seven days and leave open sessions alone.
- [x] Reopening a compressed session makes the full original context available on demand.
- [x] (agent proposal) A synthetic trial measures allocated disk space, background CPU and memory, and wake-up latency. A byte-for-byte check covers attachments, interruption and concurrent resume.
- [x] A Go Zstandard trial checks exact recovery and foreground latency under competing work. The study identifies how to schedule it away from launch and resume and what each host would need to read compressed events.

**Progress.**

- 2026-12-21 · Added.
- 2026-12-21 · The reference uses transparent macOS compression for text and a separate store for media. Compare against [UAH recovery](../design/model.md#conversation-and-recovery) with the history intact. Account for 199 and 201 separately so their savings are counted only once. Study only.
- 2026-12-21 · Started the compression study with synthetic histories only. Compare full histories with histories that omit repeated usage maps.
- 2026-12-21 · The [storage probe](203-idle-compression/storage.py.txt) skipped exactly seven days and newer, busy locks and a racing append. A writer bypassing the lock lost an append in the control.
- 2026-12-21 · [Both hosts resumed](203-idle-compression/wake.md) in all 30 warm CLI checks. UAH kept the image. Appending expanded the journal and left old events compressed.
- 2026-12-21 · Codex subagent, max effort. The [study](203-idle-compression/research.md) measured disk, CPU, memory and wake time and checked interrupted replacement. Finished events saved 18.9% of synthetic log space without repeated usage maps. An opt-in APFS trial reusing 201 is a medium change.
- 2026-12-21 · The [synthetic codec comparison](203-idle-compression/research.md#which-codec-to-try) identified LZVN in the original APFS trial. LZFSE saved 26.3% on the same fixtures with untouched journals. [Both hosts](203-idle-compression/wake.md) passed all 30 additional wake checks.
- 2026-12-22 · V01 review. The owner asked whether UAH can reuse Go Zstandard and how to keep maintenance out of startup and resume. Check the existing dependency, read paths, trigger and contention on synthetic logs. Study only.
- 2026-12-22 · Codex and a subagent tested [Go Zstandard](203-idle-compression/zstd.md) and [576 terminal launches](203-idle-compression/foreground.md). Default saved 26.6% of synthetic log allocation after removing repeated maps. A competing batch added 0.80 ms to median paired direct resume, or 2.44 ms with maps. Current readers failed on archives. Restoring plain logs recovered exact events, answers and stats. The idle schedule is a proposal.

### 204 · Group worktree notices and context updates
Worktree: `../uah-worktrees/ledger-204-group-notices` · Branch: `ledger/204-group-notices` · Base: `main`

**Intent.** Explain and group repeated worktree access notices on resume and bursts of UAH context updates. Keep permission changes visible and individual results available.

**Done when.**

- [x] A trace explains retained and dropped write access and when several context updates appear, including whether the sources are related.
- [x] Examples group the reported cases while keeping changed permissions visible and details available. (agent proposal)
- [x] A reproducible check identifies safe grouping boundaries and what to verify before implementation. (agent proposal)
- [x] A resume shows one expandable summary with warning counts and up to two affected worktree names. Details retain every path and outcome in order.
- [ ] Consecutive context corrections group separately, including on replay. Clicking or using the detailed transcript reveals topics and sizes without exposing developer text.
- [x] The two reported fixtures take fewer rows and leave permission decisions, stored events and headless output intact.

**Progress.**

- 2026-12-22 · Added.
- 2026-12-22 · One screenshot shows seven worktree grants that were not restored. The other shows eight grants kept, one dropped, another kept and another dropped (nine kept, two dropped). The reported bursts of context updates may have a separate cause. Keep this study separate from branch handoffs in 191.
- 2026-12-22 · The [resume study](204-group-notices/research.md) found seven failed grants occupied 14 rows at 80 columns. The mixed case took 22. Both caused one permission correction when effective roots changed. Branch, permission and directory instruction changes also produced four consecutive updates without sibling worktrees.
- 2026-12-22 · [Proposed summaries](204-group-notices/research.md#what-must-be-done) keep the warning count visible. Expand one group for ordered paths or topics. Keep single warnings and unrelated messages separate.
- 2026-12-22 · The [synthetic probe](204-group-notices/probe204_test.go.txt) passed inside and outside implicit writable roots. Four context updates and two later skill inputs kept distinct IDs and order on replay. The actual burst is unattributed. No runtime change.
- 2026-12-22 · V01 round 1. Owner approved the study and chose warning counts plus up to two affected worktree names on a second line. Keep all paths in expanded details. Context updates group separately. No implementation yet.
- 2026-12-22 · Owner approved implementation, merge and a patch release. Include 198–201 and 204 in v1.24.4 with core v0.16.1. Leave 202 and 203 as studies.
- 2026-12-22 · At `1eaf9fd0` the warning count and first two affected names stay visible. Click, selection, ordered details, narrow labels and a nested run fold passed.
- 2026-12-22 · The [two resume cases](204-group-notices/research.md#reproduce-the-check) fell from 14 and 22 rows at 80 columns to two rows each. Both took two at 48 and 120 too. Grant ordering, context requests, developer IDs, saved events and headless JSONL passed inside and outside implicit writable roots.
- 2026-12-22 · `1eaf9fd0` passed build, race (60 packages), both lints, Memoria (45) and preflight. `uah review` found one P2. Reproduced with loopback. Change permissions, submit a prompt about `api/main.go` under `api/AGENTS.md`, rewind the user prompt and replay. The model drops the task rules, but the transcript still counts and names the directory. Test the actual user ID, preserving the permission correction. No UAH merge or tag.

## Parked work

Checked on 2026-12-20 with `git worktree list` and `git rev-list --left-right --count main...<branch>` per repository. Unique commits describe ancestry. They do not prove that the behavior is absent from main. Do not merge or delete these refs based on this list.

- Uah `lane/mcpdefer` (`1eaf2fc2`) and `lane/planlower` (`1eaf3dfb`) both used 111 in their branch ledgers. Keep 111 reserved. `lane/allturns` (`1eaf0d86`) called its trial 110. On main 110 means verbosity. All three trials ended under 114. Selective discovery shipped separately in 189.
- Uah `lane/tuicomposer`, `study/tui-core`, `feat/background-shells`, `feat/tool-bridge` and `fix/review-agent-line` retain unique commits. Related behavior exists on main (130, 132, 142, 143 and `TestReduce_ReviewerHasNoAgentLine`).
- Core `lane/allturns`, `lane/mcpdefer`, `lane/memgrowth` and `b/verbosity` diverge from core main. `ledger/196-core` in `uah-worktrees/ledger-196-core` and `ledger/P18-core` are ancestors of core v0.16.0.
- Archived uagent `ledger/196-compat` (`1eaf013`) in `uah-worktrees/ledger-196-compat` has one unpublished commit. Its [forwarding experiment](../design/196-runtime/README.md#local-branches) never reached the old module. No runtime release depends on it.

## Done

Outcomes and commit references are historical. See [release evidence](../releases.md) for tag checks. Recover earlier detail with `git show 1eaf20aa:docs/ledger.md` or `git show 1eafdb0e:docs/ledger/LEDGER.md`.

| Date | # | Item | Outcome |
|---|---|---|---|
| 2026-12-21 | 197 | [Contributor guide and PR checks](../../CONTRIBUTING.md) | Drafts welcome, ready PRs checked. 30 offline cases passed (`1eaf8ac0`, `1eaf97c8`). [CI](https://github.com/viktordanov/uah/actions/runs/50712454014) and [docs](https://github.com/viktordanov/uah/actions/runs/50712453946) green. Hosted PR trigger unverified. |
| 2026-12-18 | P19 | [Filesystem checks and session queries](../design/P19-storage/README.md) | Read summary stamps from a compact index and skip unnecessary sorting (`1eafd60b`). |
| 2026-12-18 | P18 | [Concurrent turns and history costs](../design/P18-workers/README.md) | Batch search updates and reduce peak memory after idle (UAH `1eaf515f`, core `1eaf1fa`). |
| 2026-12-18 | P17 | [Session loading and history reuse](../design/P17-resume/README.md) | Load the picker before setup, query selected IDs and cache hidden entries (`1eafdfa0`). |
| 2026-12-18 | 196 | [One runtime](../design/196-runtime/README.md) | Ship both commands from uah-core v0.14.0 (`1eafb2de`). |
| 2026-12-18 | 192 | [Runtime integration](../design/192-runtime-integration/README.md) | Ship v1.24.0 with the shared runtime and #19–21 (`1eaf6b73`). |
| 2026-12-18 | 189 | [MCP discovery](../design/189-mcp-upgrade/README.md) | Share the filtered catalog and defer selected tools in v1.24.0 (`1eaf1231`). |
| 2026-12-17 | 195 | [Interrupted commands](../design/192-runtime-integration/results.md#correctness-and-review) | Keep the first terminal outcome and avoid repeating uncertain effects (core `c0aa057`, UAH `514ffb70`). |
| 2026-12-17 | 194 | [Provider capabilities](../design/192-runtime-integration/results.md#host-side-request-preparation) | Share provider defaults and reuse request input (core `41f51d7`, UAH `2970990f`). |
| 2026-12-17 | 193 | [Session storage](../design/192-runtime-integration/results.md#standalone-and-transport-measurements) | Stream child logs and invalidate stale append positions (core `f5e7751`, UAH `514ffb70`). |
| 2026-12-17 | 188 | [Headless runs](../design/192-runtime-integration/results.md#headless-scripts) | Complete goals and preserve answers when output pipes close (`ed831592`, `eb5646b3`). |
| 2026-12-17 | 187 | [Side questions](../design/192-runtime-integration/results.md#side-conversations) | Keep `/btw` follow-ups in memory and out of history (`2bb6edb3`, `54292892`). |
| 2026-12-17 | 186 | [Background compaction](../design/192-runtime-integration/results.md#background-compaction) | Prepare one opt-in summary and preserve new results (`e40b0d1f`, `604c60e9`). |
| 2026-12-17 | P16 | [Concurrent workers](../design/P16-scale/README.md) | Compared up to 64 workers and fixed duplicate workspace instructions (`1eafcd6c`). |
| 2026-12-17 | P15 | [Streaming](../design/P16-scale/README.md) | Reuse unchanged Markdown rows and avoid copying whole replies (`a23058b9`). |
| 2026-12-17 | P14 | [Idle memory](../design/P16-scale/README.md) | Release prompt references between turns (`070136d1`). |
| 2026-12-17 | P13 | [Operation replay](../design/P16-scale/README.md) | Decode recovery records once in uagent v0.10.1 (`1eaff9c`). |
| 2026-12-17 | P12 | [Allocation pressure](../design/P12-allocations/README.md) | Reuse bounded buffers in uah-core v0.13.0 (`1eafdc1`). |
| 2026-12-17 | P11 | [Per-worker costs](../design/P11-many-instances/README.md) | Release idle input and keep connections reusable (`44636c25`, core `1aad564`). |
| 2026-12-17 | P10 | [Resume timing](../design/192-runtime-integration/results.md#first-visible-answer) | Measured cold and warm starts. Keep connections lazy (`5318bf9c`). |
| 2026-12-17 | P9 | [History paging](../design/192-runtime-integration/results.md#history) | Bound retained pages and borrow lines when scanning (`9e46e67f`). |
| 2026-12-17 | P4 | [Command costs](../design/192-runtime-integration/results.md#command-cost) | Baseline sync policy (`4eab06b9`), superseded by [P20](../design/state.md#syncing-the-session-file). |
| 2026-12-13 | 185 | [Resume saved reviews](../guide.md#51-resume-a-session) | Open a saved review from the picker or by ID. Released in [v1.22.1](../releases.md#release-v1221) (1eafae12, merge 16266d95). |
| 2026-12-13 | 184 | [Steady transcript](../guide.md#59-compact-transcript) | Expand live parallel commands. Answers stay in place when work finishes. Released in [v1.22.1](../releases.md#release-v1221) (1eaf2fb0, merge e998f532). |
| 2026-12-13 | 183 | [Compact transcript](../guide.md#59-compact-transcript) | Click to expand commands and edits, pin the current prompt, or press Ctrl+T for all details. Tested at four terminal sizes. Released in [v1.22.1](../releases.md#release-v1221) (1eaf50a9, merge 61de5d9e). |
| 2026-12-13 | P3 | Keep resume flat in long sessions | [Checkpoint resume](../design/state.md#checkpoint-resume) cut time to the first request from 213.78 to 40.93 ms. The owner accepted the result above the 40 ms target. Released in [v1.22.0](../releases.md#release-v1220) (pins 1eafedcf, merge 51ac15b2). |
| 2026-12-13 | 179 | Reclaim managed caches | Preview inactive caches and recheck ownership and budget before explicit removal (dcf92f67) |
| 2026-12-13 | 170 | Keep prepared context current | Refresh scoped instructions and give children their parent’s applied permissions (295d6034) |
| 2026-12-13 | 178 | Page scrollback | Page earlier runs on demand, search all runs and bound layout memory (1ba23e54) |
| 2026-12-12 | 173 | Keep verified tool outcomes | Preserved verified outcomes, late results and notification retries across summaries (62e52239) |
| 2026-12-12 | 172 | Distinguish incomplete reviews | Flag incomplete and unverified reviews, preserve replies and offer strict exits (acf0c8b3) |
| 2026-12-12 | 180 | Compare upstream contracts | Replayed two sets of eight pinned files offline. Flagged prompt, schema and service tier conflicts. Six wire checks passed. No upstream change adopted. (3fada2d1) |
| 2026-12-12 | 181 | Prepare packages offline | Verified dry-run notes and both package recipes twice on v1.21.0. Missing or swapped archives fail before publication. No release workflow changes. (fa669986) |
| 2026-12-12 | 171 | Bound optional MCP startup | Optional servers share 250 ms, scoped requests await named tools (b4a0fc27) |
| 2026-12-12 | 176 | Generate model catalog updates | The pinned tag and approved export reproduce 167 with no model lost. A second run rewrites nothing. The client version remains a proposal ([refresh](../../internal/models/README.md#refresh-the-bundled-catalog)) (292e221a) |
| 2026-12-12 | 175 | Account for session disk use | `uah sessions du` measures each session by category without opening the index. It identified 105.3 MiB in legacy caches and left 2,069 fixture paths unchanged. The median scan took 42 ms. (1e3a24cc) |
| 2026-12-12 | 177 | Pin Memoria consistently | The local wrapper and managed action both use 0.9.2. A mismatched executable stops before review or check (faee39c9) |
| 2026-12-12 | 174 | Highlight streaming code once | Reuse completed rows and defer syntax colors to fence closure or the final message. Same final screen, 2,012 to 147 ms of drawing at 30 fps (3f284c27) |
| 2026-12-12 | 182 | Remove accidental test dependencies | Path, proxy, timer and network checks isolated. All 57 fixtures in the dry run. Result caching remains under 128 (2a3ce8c0) |
| 2026-12-12 | 169 | Show images in the transcript | Thumbnails of pasted images above the prompt and previews under your messages, in kitty, Ghostty and iTerm2 3.6+; released in v1.21.0 ([record](../design/inline-images.md)) |
| 2026-12-12 | 167 | GPT-6.3 Astra and Codex 0.177 | gpt-6.3-astra listed and the default, persistent mode; released in v1.21.0 ([record](../design/gpt-6-3.md), [design](../design/persistent-mode.md)) |
| 2026-12-12 | 166 | Review with instructions, and a session to continue | Instructions with any review target, findings kept for the session that continues; released in v1.21.0 ([design](../design/review.md)) |
| 2026-12-04 | 164 | Compaction quality after many rounds | 8,000-token ledger after the 4,000-token S1c trial, released in v1.19.0 ([results](../design/compaction-quality/README.md), [design](../design/compaction-strategies.md)) |
| 2026-12-03 | 162 | Prompts from below the root agent | Commands have no terminal (uah-core v0.11.1); subagent questions and agent views; released in v1.20.0 ([design](../design/subagent-questions.md)) |
| 2026-12-03 | 165 | One model profile in the harness | `internal/models/profiles.go`, read by the meter and estimate; released in v1.19.0 ([design](../design/model-profile.md)) |
| 2026-12-03 | 163 | Compaction after every command on gpt-6.2-astra | Developer messages stop piling up; a futile auto-compaction stops; released in v1.18.1 (1eaf08ea) |
| 2026-11-27 | 161 | `uah exec - -m x` dropped `-m` | urfave/cli v3.14.0; v1.18.0 (1eaffbff) |
| 2026-11-27 | 160 | New settings after an update | A one-time notice, `uah config update`; v1.18.0 (1eaf2d6e) |
| 2026-11-27 | 159 | The advisor tool | A model or a command backend; v1.18.0 (1eaf9acc) |
| 2026-11-15 | 158 | Long waits re-asked every few minutes (issue #10) | `max_wait` 1 h (uah-core v0.11.0); v1.17.0 (1eaf1140) |
| 2026-11-10 | 157 | Automatic compaction failed past the window | Newest outputs stubbed to 95%, as Codex; v1.16.2 (1eafbc63) |
| 2026-11-05 | 156 | A state-directory warning on every prompt in `~` | Dropped from the transcript; v1.16.1 (1eafc551) |
| 2026-11-05 | 155 | Wrapped web URLs opened cut short (issue #9) | OSC 8 web links; v1.16.1 (1eaf9863) |
| 2026-11-05 | 154 | The disk limit killed sessions that built Go code | Scratch directories excluded (uagent v0.9.2); v1.16.1 (1eaf6a0d) |
| 2026-10-27 | 153 | Multi-megabyte request bodies (issue #8) | zstd, turn state, the Responses WebSocket; v1.16.0 (1eaf157e) |
| 2026-10-27 | P2 | Compress request uploads | zstd level 3 on openai-codex, bodies 1.4–2.6× smaller (1eaf5dad) |
| 2026-10-23 | 152 | The question picker cut descriptions (issue #7) | v1.14.2 (1eafa011) |
| 2026-10-22 | 151 | Code blocks cut off at the width | Wrapped with `↪`, copied whole; v1.14.1 (1eaf70a5) |
| 2026-10-21 | 150 | A stalled model stream waited 5 minutes | Idle timeout 90 s; v1.14.0 (1eafd1ad) |
| 2026-10-21 | 149 | Working in the home or state directory | Allowed by default, `block_state_in_workspace`; v1.14.0 (1eaf46f4) |
| 2026-10-17 | 148 | A session with history but no run record | v1.13.1 (1eafa2ab) |
| 2026-10-16 | 147 | Token statistics across sessions | `uah stats`; v1.13.0 (1eaf427f) |
| 2026-10-16 | 146 | The session's status waits for its subagents | A silent subagent stopped after 20 minutes; v1.12.2 (1eaf7b91) |
| 2026-10-14 | 145 | Color in the CLI's listings | `cmd/uah/style.go`; v1.12.1 (1eaf903b) |
| 2026-10-13 | 144 | Program status | OSC 7501; v1.12.0 (1eafcc15) |
| 2026-10-13 | 143 | Scripted tool calls | `uah tool` through the tool bridge; v1.11.0 (1eaf8ac8) |
| 2026-10-12 | 142 | Background shells | `background`, `wait_shell`, `kill_shell`, `/ps`; v1.10.0 (1eafdc87) |
| 2026-10-06 | 141 | Auto-review requests as Codex sends them | `[review] guardian_markers`, off by default; billing effect not measured (1eaf4009) |
| 2026-10-06 | 140 | Subagents are micromanaged | Results reach the live run, calm waits; v1.9.6 (merged 5b8ef881) |
| 2026-10-05 | 139 | A `/review` that ran 1h 24m | Ends at its first answer; v1.9.5 (merged 1eaf9b43) |
| 2026-10-05 | 138 | File paths as links | OSC 8 links and the peek overlay; v1.9.5 (merged d1322b7b) |
| 2026-10-05 | 137 | Scroll back and copy without the screen moving | The pill and the copy toast; v1.9.5 (merged d1322b7b) |
| 2026-10-05 | 136 | Show what `/review` does and what it found | Steps, priority, confidence; v1.9.3 (merged dd250a78, 1eaf9c63) |
| 2026-10-04 | 135 | The shell and a stripped environment | The login shell when `SHELL` is unset; v1.9.2 (merged ba641e36) |
| 2026-10-04 | 133 | Session folder grants | Sibling worktrees writable; one spelling for sandbox paths; v1.9.1 (merged ff0e71e2) |
| 2026-10-04 | 132 | uah's own TUI core in place of Bubble Tea | Own loop and line renderer; v1.9.0 (merged a191c3f9) |
| 2026-10-04 | 131 | A tool policy for headless, read-only queries | `[tools] allow` and `deny`, `--tools`; v1.8.5 (merged 1eaf633d) |
| 2026-10-04 | 130 | uah's own composer | Replaces bubbles/textarea; v1.9.0 (1eaf4c90) |
| 2026-10-04 | 129 | Memory after streaming | Two leaks outside the TUI fixed; v1.8.5 (1eaf4cab) |
| 2026-10-04 | 127 | Review fixes for the sandbox and the rules | v1.8.4 (1eaf1a1d) |
| 2026-10-04 | 126 | Review fixes for `uah exec`, resume, `--no-instructions` | v1.8.4 (1eaf7217) |
| 2026-10-04 | 125 | Subagent settings follow the parent and the child | v1.8.4 (1eaf4758) |
| 2026-10-04 | 124 | MCP HTTP credentials stay at the server's origin | v1.8.4 (1eaf2358) |
| 2026-10-04 | 123 | MCP, completed | Resources, prompts, restarts, logins in a session; v1.8.4 (merged 1eafc9fa) |
| 2026-10-04 | 122 | Auto-review works as Codex's | One reviewer conversation per session; v1.8.4 (merged 1eaf30c9) |
| 2026-10-04 | 121 | Crash cleanup never signals a reused process group | v1.8.4 (merged 1eafdc18) |
| 2026-10-04 | 115 | `/goal` | Codex's `/goal` with a budget and caps; v1.8.4 (merged 1eafc40f) |
| 2026-10-03 | 120 | `/review` improvements after the comparison with Codex | v1.8.3 (1eafb5c5) |
| 2026-10-03 | 119 | The status line keeps its times at any width | v1.8.3 (1eafc205) |
| 2026-10-03 | 118 | Blocking questions with options | v1.8.2 (`docs/design/questions.md`) (1eaf385d) |
| 2026-10-03 | 117 | Context preparation as a user-facing feature | The guide, `uah prompts status` and `prune`, system skills; v1.8.1 (1eafc85c) |
| 2026-10-03 | 114 | Dropped after measurement for v1.8 | Dropped: deferred MCP tools, plan−1/−2, `all_turns`, Responses Lite; branches kept (1eaf0344) |
| 2026-10-03 | 113 | Effort updates: no setting, and a fallback | v1.8.0 (1eaff056) |
| 2026-10-03 | 112 | Effort changes keep the prompt cache | Codex's `configuration_update`, 99.5% cached; v1.8.0 (1eaf638b) |
| 2026-10-03 | 110 | The model's verbosity as Codex sends it | `model_verbosity` (1eafdcc0) |
| 2026-10-03 | 109 | Prompt cache misses by cause in `/usage` | `cachestats`; v1.8.0 (1eafe699) |
| 2026-10-03 | 108 | Context preparation, round 2 | `@` includes, a developer message, modules; v1.8.0 (1eafaa7c) |
| 2026-10-03 | 107 | Context preparation | One prepared message per new session (1eafe520) |
| 2026-10-03 | 106 | Network commands escalate on the first try | −26% wall on `curl-parallel-nohint` (1eafd7ff) |
| 2026-10-02 | 105 | The model variables are `UAH_LLM_*` | No fallback; v1.7.4 (1eaf280a) |
| 2026-10-02 | 104 | Tests never read the real home | `harnesstest.Isolate` (1eaf1a68) |
| 2026-10-02 | 103 | `TestVariables` no longer counts the list's own declaration | Review round 2 (1eaf1a68) |
| 2026-10-02 | 102 | apply_patch writes all or nothing | Review round 2 (1eaf1a68) |
| 2026-10-02 | 101 | A PreToolUse hook's `"allow"` approves the call | Review round 2 (1eaf7c73) |
| 2026-10-02 | 100 | Trust for a scriptless project hook holds only in its workspace | Review round 2 (1eaf7c73) |
| 2026-10-02 | 99 | A `forbid` rule refuses a command that does not split, yolo too | Review round 2 (1eaf7c73) |
| 2026-10-02 | 98 | The TUI sends in the order typed | Chained session calls; fixed a flaky test (1eaf8c90) |
| 2026-10-02 | 97 | An unsupported MCP `auth` fails only that server | Review round 2 (1eaffbc4) |
| 2026-10-02 | 96 | An MCP 401 on a call makes the server `needs_login` | Review round 2 (1eaffbc4) |
| 2026-10-02 | 95 | MCP close is terminal | Review round 2 (1eaffbc4) |
| 2026-10-02 | 94 | Approvals for parallel tool calls run at once | Four escalations 11.9 s → 3.5 s (1eafb6a7) |
| 2026-10-02 | 93 | uah-core, uah's own runner | Derived from unreal-agent; v1.7.1 (1eaf0153) |
| 2026-10-02 | 92 | Adaptive effort | 1 step: −22% wall, −31% cost against Codex on the full suite (1eaf7683) |
| 2026-10-02 | 91 | The model isn't woken just to hear a call is running | Model time −19%, requests −25% (1eafb7df) |
| 2026-10-02 | 90 | apply_patch is a freeform tool, as in Codex | −24% wall, −26% output tokens, same pass rate (1eaf972e) |
| 2026-10-01 | 89 | Large sessions load and turn with less CPU and memory | tui/large 589 → 130 MB allocated (1eaf186b) |
| 2026-10-01 | 88 | Session writes synced in groups | 51 → 21 syncs a turn; turn/small 495 → 382 ms (1eaf85ea) |
| 2026-10-01 | 87 | The compaction eval never re-runs a command; old subagents keep their role note | Canceled ops at the cut (1eaf7e44) |
| 2026-10-01 | 86 | A calmer idle TUI and steadier tests | Idle wakeups 326 → 165 a second (1eaf27df) |
| 2026-10-01 | 85 | Fewer disk writes, a mistyped host fails after 30 s, the settle race | turn/small 1.54 → 1.02 MB written (1eafd8d4) |
| 2026-10-01 | 84 | A forked subagent no longer re-runs the parent's commands | fork/large 33 s → 1.6 s (1eaf71a3) |
| 2026-10-01 | 83 | A performance harness and a tools directory | `tools/perf`, `tools/README.md` (1eaf2beb) |
| 2026-10-01 | 82 | Subagents waste fewer tokens | Children share the parent's system prompt (1eaf31b1) |
| 2026-10-01 | 81 | Faster forks and run starts, shared connections | 84 MB fork 5.5 s → 0.4 s; unreal-agent v0.2.0 (1eafd1fa) |
| 2026-10-01 | P6 | Upstream Bubble Tea: park the idle frame ticker | charmbracelet/bubbletea#1832 opened; superseded by 132 (1eaf2977) |
| 2026-10-01 | P5 | Upstream unreal-agent: request encoding and resume | In the fork v0.3.2: turn/large 2.58 → 0.86 GB allocated (1eaf98dc) |
| 2026-09-30 | 80 | Keep the queue across restarts | The sidecar's `queued` (1eaf3f50) |
| 2026-09-30 | 79 | Three ways to send while the agent works | ctrl+enter now, enter after the tool call, tab later (1eaf971f) |
| 2026-09-30 | 78 | The status line names the wait | `State.CurrentWait`; esc esc forces the stop (1eaf111d) |
| 2026-09-30 | 77 | Stalled or dropped model requests found and retried visibly | One observer per request, timeouts, waiting for the network (1eaf9857) |
| 2026-09-30 | 76 | Send keys as Codex binds them | enter steers, tab queues (1eaffccd) |
| 2026-09-30 | 75 | Clearer tool calls | `internal/cmdparse` (Codex's `parse_command`), labels, error lines (1eaf03aa) |
| 2026-09-30 | 74 | Prompt history per folder | Each line records its workspace (1eafe948) |
| 2026-09-30 | 73 | `/model` asks for the effort | A two-step picker, as Codex (1eafd9f4) |
| 2026-09-30 | 72 | A never-used session resumes under its ID | History is never replaced (1eaf495a) |
| 2026-09-30 | 71 | MCP servers connect when a session opens | Before the first message (1eaf46ea) |
| 2026-09-30 | 70 | Remote compaction on OpenAI providers | The server's encrypted item, local summary as fallback (1eaf25e6) |
| 2026-09-30 | 69 | Compaction you can measure | Offline eval harness, per-compaction stats, the state ledger, elision (1eaf25e6) |
| 2026-09-30 | 68 | Prompt history and a taller composer | ↑/↓ and ctrl+r in Codex's `history.jsonl` (1eaf2fab) |
| 2026-09-30 | 67 | Yolo mode | BREAKING: `--yolo` replaces full access (1eafd5f5) |
| 2026-09-30 | 66 | Codex 0.159.1 and gpt-6.1-sol by default | Catalog, `client_version`, effort `ultra` (1eafbede) |
| 2026-09-30 | 65 | `/diff` and `/review` | Read-only reviewer with Codex's rubric (`docs/design/review.md`) (1eaf7a2b) |
| 2026-09-30 | 64 | Web search | `web_search` live by default; searches put back into later requests (1eaf998f) |
| 2026-09-30 | 63 | A Codex-based default system prompt | Codex's template with nine hunks (`docs/design/system-prompt.md`) (1eaf5320) |
| 2026-09-29 | 62 | No wall-clock limit on a turn | `--timeout` and its 30 m default removed (1eaf0f91) |
| 2026-09-29 | 61 | ctrl+g opens the prompt in `$VISUAL` / `$EDITOR` | `docs/design/editor.md` (1eaffdbc) |
| 2026-09-29 | 60 | The session file as a versioned format | `internal/sessionfile` and a reader test (d44ecbcf) |
| 2026-09-29 | 59 | The terminal title shows the state | Title only; the OSC 9;4 bar removed on the owner's word (65bab379) |
| 2026-09-29 | 58 | `uah exec` | `-`, `--ephemeral`, `-o`, `--json`; `run` an alias (65bab379) |
| 2026-09-29 | 57 | `uah sessions rm` | With runs, index rows and subagents (c5c80615) |
| 2026-09-29 | 56 | A change signal | `last_sequence` in the sidecar (92ef4af5) |
| 2026-09-29 | 55 | Session lookup in the sidecar | `workspace`, `first_prompt`, `last_activity`; `--workspace`, `--since` (92ef4af5) |
| 2026-09-29 | 54 | Subagents fire subagent hooks only | `SubagentStart`; `agent_id`, `parent_session_id` (01a1dd6f) |
| 2026-09-29 | 53 | Configuration layers | `config.d/*.toml` and `UAH_EXTRA_CONFIG` (01a1dd6f) |
| 2026-09-29 | 52 | `--session-id <uuid>` | A new session with that ID (f1e3f362) |
| 2026-09-29 | 51 | One engine: the process engine removed | BREAKING: `--engine`, `UAH_ENGINE` gone (71124014) |
| 2026-09-28 | 50 | The ChatGPT token stays fresh (GitHub #1) | `codexauth` refreshes as Codex does (3394753e) |
| 2026-09-28 | 49 | Newlines after a paste (GitHub #2) | `MaxContentHeight` lifted to 10,000 lines (1c89e8a0) |
| 2026-09-25 | 48 | Select and copy inside the TUI | Drag, double and triple click, copy on release (598fd18e) |
| 2026-09-25 | 47 | Rich text as a core subsystem | Markdown on goldmark, incremental by block, benchmarks gate it (7120a161) |
| 2026-09-25 | 46 | Transcript editing, as Codex's backtrack | esc esc or `/rewind`; the old branch stays on disk (14033613) |
| 2026-09-25 | 45 | Streaming the answer | The transport tees the SSE body; the runner unchanged (`docs/design/streaming.md`) (98c51960) |
| 2026-09-25 | 44 | The system prompt from a file | `model_instructions_file`, `uah prompts init` (e6a2b967) |
| 2026-09-25 | 43 | One home, `~/.uah` | `internal/home`, `UAH_HOME`, project files in `.uah/` (2c9a9f83) |
| 2026-09-25 | 42 | ctrl+enter on an empty composer sends the queue | `Session.SteerQueued` (e104cf41) |
| 2026-09-25 | 41 | Survive a lost connection | 10 attempts by default, retries shown in the TUI (cccbe2d8) |
| 2026-09-24 | 40 | Who answers an approval follows the permission mode | `approvals_reviewer` defaults to `user` (6b300551) |
| 2026-09-24 | 39 | Subscription usage | `uah usage`, `/status` rows, the footer's window, warnings (49c9f28a) |
| 2026-09-24 | 38 | `!` shell mode | Codex's `<user_shell_command>` record (`docs/design/shell-mode.md`) (fe2149b8) |
| 2026-09-24 | 37 | Pasting images | ctrl+v and alt+v, `[Image #N]`, sent as a ViewImage result (`docs/design/images.md`) (9337c33e) |
| 2026-09-24 | 36 | The composer's λ on its first row only | Done (36541b6a) |
| 2026-09-24 | 35 | Codex subscription usage (spike) | `docs/design/usage.md` (7319d289) |
| 2026-09-24 | 34 | The resume hint on quit | Printed as Codex does (638c81b8) |
| 2026-09-24 | 33 | The process engine made solid | Shared behavior in one place (the engine was removed in 51) (cdeb0880) |
| 2026-09-24 | 32 | A real probe of fork prompt-cache reuse | Partial reuse on openai-codex (`docs/design/subagents.md`) (3c5a1dd8) |
| 2026-09-24 | 31 | Custom agents as Markdown | Front matter agents; subagents never start subagents (3c5a1dd8) |
| 2026-09-24 | 30 | Prompts you can customize | `[review] policy_file`, `uah prompts init` and `show` (516f5d72) |
| 2026-09-24 | 29 | MCP approvals from the CLI and the prompt | `uah mcp approve`, "don't ask again"; the guard hook became `forbid` rules (516f5d72) |
| 2026-09-24 | 28 | Tests for the process engine, codexauth, the notification codec; a complexity backstop | Done; CI race fixed (13921e36) |
| 2026-09-24 | 27 | Session settings kept with the session | Model, effort, fast mode, permission mode in the sidecar (c715ebc3) |
| 2026-09-24 | 26 | Permission modes on shift+tab | Read only, workspace, auto (c715ebc3) |
| 2026-09-24 | 25 | `/config` | The basic settings in the TUI, saved through `tomledit` (96e52d81) |
| 2026-09-24 | 24 | Compaction you can configure | Codex's keys plus `compact_model`, `compact_effort` (96e52d81) |
| 2026-09-24 | 23 | Quality pass over the new concepts | All 26 survey findings fixed, 2 of them after item 28 (74863e2c) |
| 2026-09-24 | 22 | Subagent handling | Steer in the agent view, Codex's notifications, run IDs (uagent v0.4.3) (788c5516) |
| 2026-09-24 | 21 | Model catalog from the provider, as Codex | `internal/models`, cached, with a bundled fallback (03fb46dd) |
| 2026-09-24 | 20 | Diff rendering like Codex and Claude Code | Codex's `apply_patch` with diffs in the transcript (8358667c) |
| 2026-09-24 | 19 | The chosen TUI look | Amber, the λ band, the tool column; the choices are in git history (3d035cbf) |
| 2026-09-24 | 18 | MCP validated for production | OAuth, `uah mcp`, `/mcp` (1963f970) |
| 2026-09-24 | 17 | Subagents validated for production | Children identical to the main agent but their nested session ID (99fa77c0) |
| 2026-09-24 | 16 | Compaction validated for production | Checked against Codex and hardened (3e32c024) |
| 2026-09-24 | 15 | Module READMEs and the root README as a guide | Done (209a0dbb) |
| 2026-09-24 | 14 | Shell completion: bash, zsh, fish, pwsh | `uah completion` (3e32c024) |
| 2026-09-24 | 13 | `/context` like Claude Code | A 10×10 grid of the last request (3e32c024) |
| 2026-09-24 | 12 | Subagents: research and plan | Plan in `docs/design/subagents.md`, then built (caec5480) |
| 2026-09-24 | 11 | `uah doctor`, content-based hook trust, crash-recovery test | Doctor checks; crash cleanup in uagent v0.4.2 (04ab76bc) |
| 2026-09-24 | 10 | Configuration reference and `uah config` | `docs/configuration.md` with a reflection test (35affe7e) |
| 2026-09-24 | 9 | Hooks for the new features | `PermissionRequest`, `PreCompact`, MCP names in tool hooks (8aac7db7) |
| 2026-09-24 | 8 | AGENTS.md and skills parity with Codex | Codex's discovery keys and skills (9d1a05ff) |
| 2026-09-24 | 7 | `/` menu and `@` mentions | Command and value completion, fuzzy `@` file search (7e095c85) |
| 2026-09-24 | 6 | Session storage index and the `/status` activity heatmap | SQLite index with FTS5, rebuildable from files (bb5c4898) |
| 2026-09-24 | 5 | MCP | Official Go SDK, stdio and streamable HTTP, Codex's config format (ef68e340) |
| 2026-09-24 | 4 | Compaction, Codex's way, and the context meter | User messages kept verbatim, Codex's prompt, the meter (104fe4ea) |
| 2026-09-24 | 3 | Sandbox phase 3: auto-review and the one-shot model call | `internal/review` on `codex-auto-review`, fail-closed; `internal/llmcall` (35c44973) |
| 2026-09-24 | 2 | Sandbox phase 2: approvals, rules, configured approvals | Codex's escalation prompt, `prefix_rule` rules, "don't ask again" (7b5d5f51) |
| 2026-09-24 | 1 | Quality pass | Lint for linux and darwin in CI, package audit in `architecture.md` (1f5ebd70) |
