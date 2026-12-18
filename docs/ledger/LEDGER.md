# Ledger

What is open, what the owner wants from it and why, and how far it has come. This file is the source of truth for intent; research and implementation follow it. Nothing outside it gets built: an idea that comes up while working goes under [Later](#later).

The `ledger` skill (`.claude/skills/ledger/SKILL.md`) holds the process. [RESEARCH.md](RESEARCH.md) is the brief for research agents, [AGENT-RULES.md](AGENT-RULES.md) the rules for any agent that builds, runs or tests uah. Views group work on the [v1.24 runtime](RUNTIME-VIEW.md), [compaction](COMPACTION-VIEW.md) and the permanent [Bugs list](BUGS-VIEW.md). An item's results go in its folder `NNN-shortname/`. Designs that outlive an item stay in [docs/design](../design/).

The ledger is for big ideas and bigger efforts; bugs and small fixes go on the Bugs list or get fixed directly. Until 2026-12-02 the ledger was `docs/ledger.md` (`git show 1eaf20aa:docs/ledger.md`).

## Open

| # | Item | Status | Next |
|---|---|---|---|
| P1 | Calibrate the performance harness against real use | in progress | Synthetic controls are complete. Keep live startup and real-use calibration separate |
| P7 | An agent-level harness and improvement loop | in progress | Agent: build the improvement loop; the harness is in use |
| P8 | An open-source benchmark subset for harness comparisons | open | Research: survey the public benchmarks |
| P20 | Optimization pass after v1.24.2 | in progress | Agents: measure each change against the [baseline](P20-baseline/README.md), interleaved |
| 116 | A new name for uah | open | Owner: deferred, the name stays for now |
| 128 | Go test result cache in GitHub Actions | open | Agent: measure the gain, then build the plan in the section |
| 134 | Keep reviewing the sandbox's path spellings and symlinks | open | Agent: review rounds on `internal/sandbox` and `internal/patch` until clean |
| 168 | Audio input | open | Not started |
| 190 | Multiple logins | open | Study explicit account selection and isolation |
| 191 | Git worktrees | open | Explore how to show, branch and move work |

Status: `open` · `researching` · `researched` · `in progress` · `ready for review` (prepared work waiting for the owner's opinion) · `done` · `dropped`. Numbers are never reused. The `P` prefix marks performance work. **(from Claude)** marks intent the owner has not stated.

## Direction

- **Optimize for many instances** (owner, 2026-12-17). Keep idle and active overhead low as features grow. Favor simpler ownership and a repeatable workflow.
- **Keep uah-core separate** (owner, 2026-12-16). Share runtime behavior across runners and measure whole operations. Keep product decisions in UAH. See the [v1.24 tracks](RUNTIME-VIEW.md).

- **Codex is the reference.** **(from Claude, read from the items)** uah does what Codex does, checked against its source, and says where it differs. Where measured it goes further: the owner wants to "beat Codex's compaction" (164).
- **Distance from Unreal Agent** (owner, 2026-10-02): uah-core is uah's own runner (93), the variables are `UAH_LLM_*` (105); a new name is deferred (116).
- **Measure, then keep.** **(from Claude, read from the items)** A change to how the agent works is measured (P7, 164) and kept only if it wins without losing quality (90, 91, 92, 114).
- **Performance for what a person feels:** starting and resuming, long sessions, slow networks, an idle TUI; not the harness's own numbers (P1 to P8).
- **Lean on libraries**, one concern per file ([AGENT-RULES.md](AGENT-RULES.md), rules 1 and 2).
- **Models are handled in one place** (owner, 2026-12-02): "different models count tokens differently. That feels like something we should be able to centrally handle on a harness model interface" (165).

## Later

Ideas and owner decisions that are not items. The owner promotes one to an item.

- A small model picks each turn's effort instead of adaptive effort's fixed rule (owner, 2026-10-02); compare with agentbench, latency and cost included.
- Stop reading `~/.codex/AGENTS.md` and `~/.codex/skills` by default; `uah import codex` copies them once, `codex_home = true` keeps sharing (owner, 2026-09-25).
- Rewrite the repository history as agreed on 2026-09-29 (generic names in design records, tags moved, old history backed up).
- Subagents: stop a child while the parent is idle; Codex's v2 tools, `items`, `fork_context`, and its completion notification ([subagents](../design/subagents.md)).
- Auto-review (122): the API-key provider reviews with the session model; the reviewer restarts at 100,000 tokens instead of compacting.
- Approvals: a text field for "No, and tell the agent"; a per-session cache of approved commands.
- MCP: resource subscriptions and resource-template mentions; Codex has neither ([MCP design](../design/mcp.md)).
- Compaction: compact with the old model before a switch to a smaller window, as Codex; Claude Code's "Compact Instructions".
- `/config`: `/config key=value`, a search field, more rows (network access, the reviewer).
- From the Pi study (2026-10-03), OpenTelemetry export and a `statusLine` command. Side questions moved to 187.
- Owner: the GitHub description still says "running on unreal-agent" (checked 2026-10-04).
- Owner decision: a PreToolUse "allow" beats `approval_policy = "never"` today; keep it, or let `never` win.
- Owner decision: remove the legacy `UAGENT_CONFIG` and `UAGENT_STATE_DIR` warnings (`internal/home/home.go`).
- Parked branches from 114 (`lane/mcpdefer`, `lane/planlower`, `lane/allturns` in uah and uah-core): keep; do not delete without the owner.

## Items

### P1 · Calibrate the performance harness against real use

[Runtime view](RUNTIME-VIEW.md) covers synthetic controls only.

**Intent.** Make the [performance harness](../../tools/perf/README.md) match real use: test sessions that compact as real ones do (the large fixture never compacts, so its 20 MB requests overstate a real one, capped near 1 MB), a launch-to-prompt scenario (login, model list, MCP connect), memory over a long session, and `-real ~/.uah` as a regular run.

**Progress.**
- 2026-10-01 · Added with the performance lane.
- 2026-12-16 · `4eab06b9` added compacted, missing-checkpoint, interrupted and long synthetic controls. Opening with a checkpoint took 42 ms against 228 ms without one in the first five-sample run.
- 2026-12-16 · [Local results](192-runtime-integration/results.md#isolating-fork-and-resume-work) · The same compacted input took 41.5 → 41.8 ms to first request with its checkpoint and 221.5 → 149.0 ms without it. The interrupted tool ran once across both runners.

### P7 · An agent-level harness and improvement loop

Harness: [tools/agentbench](../../tools/agentbench/README.md).

**Intent.** Coding tasks with pass/fail checks, run by `uah exec` and `codex exec` on the same model and effort with repeats, each run's timeline and critical path recorded. Then a loop where an analysis agent proposes one change at a time, tried behind a flag and kept only if it wins on time or tokens without losing pass rate. Real model calls approved by the owner ("Full harness and loop").

**Progress.**
- 2026-10-01 · Harness built (1eaf330f, 1eafe446): 35 tasks from the owner's session archetypes, one timeline for uah and Codex, a report against Codex.
- 2026-10-02 · 40 tasks (1eaf62f1): a 27,000-line vendored repository, CI logs, follow-up prompts; the timeline records compactions. Smoke: 9 of 9 passed.
- 2026-10-02 · **(from Claude, read from the rows)** It measured 90, 91, 92, 94 and 106; the full suite (35 × 10) gave 92's −22% wall and −31% cost against Codex. The loop is not built.

### P8 · An open-source benchmark subset for harness comparisons

**Intent.** The owner, 2026-10-02: survey the public benchmarks used to compare agent harnesses and models (Terminal-Bench, SWE-bench Verified and its successors, multi-language ones), pick the most trusted, and build a small, diverse subset that agentbench (or Harbor) runs for uah and Codex, for the quality work (`/review` and beyond).

**Progress.**
- 2026-10-02 · Added (1eaffac1).

### P20 · Optimization pass after v1.24.2

Folder: [P20-baseline](P20-baseline/README.md)

**Intent.** The owner, 2026-12-18, after a review of what v1.24.0 to v1.24.2 missed: fix the significant structural costs it found, such as shell startup files on every command, storage flushes per command, paging lost after a rewind and repeated full replays, and measure every change against one recorded baseline with base and candidate interleaved.

**Progress.**
- 2026-12-18 · Baseline at `1eaf6ffe` with uah-core v0.15.2: a one-command turn took 108 ms with `/bin/sh` and 167 ms with fish and its configuration. A saved rewind raised the large resume's first frame from 34 to 94 ms. Cache accounting for `/status` took 88 ms on the large fixture.
- 2026-12-18 · Storage flushes: on macOS the session log and uah-core v0.16.0's capture files now sync with a write barrier (`F_BARRIERFSYNC`) instead of a full flush. A full flush stays before a call's effects: at dispatch, and for a response with calls when gate hooks are configured. This reverses P4's "keep the durability policy", by the owner's decision on 2026-12-18: a power loss may lose the last tool calls, but recovery still sees a prefix of the session ([state](../design/state.md#syncing-the-session-file)). Sandboxing scripts export temporary and uah variables without `env`. Four interleaved rounds against `1eaf4c03`: a one-command turn 83.6 → 57.5 ms with `/bin/sh` and 150.3 → 116.7 ms with fish; eight commands 221.2 → 76.0 ms and 250.6 → 152.9 ms; a sandboxed `sh -c true` 15.5 → 14.3 ms. Grouping the remaining syncs would save under 15%, so it was left out.
- 2026-12-19 · Released in [v1.24.3](#release-v1243) with the storage flushes, fish snapshots, subagents that keep their parent's tools, the lazy reviewer view, incremental `/status` accounting, cheaper cited streaming and subagent frames, and modernc SQLite v1.64.0. [Four interleaved rounds](P20-baseline/README.md#release-v1243-compared-with-the-baseline) against `1eaf6ffe`: eight `/bin/sh` commands 204.8 → 68.8 ms, eight fish commands 237.7 → 74.3 ms, idle live heap 3.78 → 2.13 MiB. A saved rewind still slows the large resume's first frame (81 ms in that run).

### 116 · A new name for uah

**Intent.** The owner, 2026-10-03: a new name, to finish distancing uah from Unreal Agent: a harness shaped by benchmarking, exploration, and tuning to different uses.

**Progress.**
- 2026-10-03 · Deferred by the owner; the name stays for now.

### 128 · Go test result cache in GitHub Actions

**Intent.** The owner, 2026-10-04: "Go test result cache in GitHub Actions, if possible": CI reuses the test results of packages that did not change.

**Progress.**
- 2026-10-04 · Analysed, not built. `setup-go`'s cache is keyed on `go.sum` and saved only on a miss, so new results never reach it. Plan: `cache: false`, an `actions/cache` step for GOCACHE keyed per run with per-job `restore-keys`, trimming, and modification times reset from git (Go keys results on opened files' mtimes). Risks: a cached pass hides a flaky test or a rare race; keys must include the ref. Measure the gain first.

### 134 · Keep reviewing the sandbox's path spellings and symlinks

**Intent.** The owner, 2026-10-04, after v1.9.1: seven security review rounds of 133 kept finding edge cases (5, 4, 3, 2, 2, 6, 4 findings), mostly in the sandbox: unlistable directories, protected symlinks into other roots, the order of bubblewrap binds. Keep reviewing until a round is clean.

**Progress.**
- 2026-10-04 · 133 shipped with every finding fixed and `sandbox.Canonical` as the one spelling point. Left: `uah exec` review rounds on `internal/sandbox` and `internal/patch`; the bubblewrap tests on a Linux machine; `CanWrite` with a large `$TMPDIR` (about 2 ms at 8,700 entries).

### 168 · Audio input

**Intent.** The owner, 2026-12-12: "Audio input is interesting. Let's add it to the ledger." gpt-6.3-astra's catalog entry lists `audio` among its input modalities (167). Not started: what Codex does with it, and what uah would take as input (a file, the microphone).

**Progress.**
- 2026-12-12 · Added.

### 190 · Multiple logins

**Intent.** Explore keeping multiple logins available without confusing the active account or the account used by an existing session.

**Progress.** 2026-12-16 · Start with explicit named profiles. Pin each open session to one identity. Keep its credentials, limits, sockets and continuation state separate. Ask before changing the account that will receive existing history. See [P10](../design/P10-resume-latency/research.md).

### 191 · Git worktrees

**Intent.** Make the active worktree and branch obvious. Consider how a user could start a branch, work in a separate tree or move work between trees while preserving what belongs to each conversation.

**Progress.** 2026-12-16 · Show the worktree root and branch in the footer and picker, including detached HEAD. Offer a clean new branch in a sibling tree. Make moving an explicit handoff at an idle boundary, with a preview of dirty files, running tools and new workspace trust. Keep original history anchored to its tree. Never auto-stash, delete a tree or transfer permissions silently.

## Done

Newest first. The hash is the commit that recorded the item done, usually the change itself or the merge that brought it to `main`; the old ledger's full row is in `git show 1eaf20aa:docs/ledger.md`.

| Date | # | Item | Outcome |
|---|---|---|---|
| 2026-12-18 | P19 | [Filesystem checks and session queries](P19-storage/README.md) | Read summary stamps from a compact index and skip unnecessary sorting (`1eafd60b`). |
| 2026-12-18 | P18 | [Concurrent turns and history costs](P18-workers/README.md) | Batch search updates and reduce peak memory after idle (UAH `1eaf515f`, core `1eaf1fa`). |
| 2026-12-18 | P17 | [Session loading and history reuse](../design/P17-resume/README.md) | Load the picker before setup, query selected IDs and cache hidden entries (`1eafdfa0`). |
| 2026-12-18 | 196 | [One runtime](196-runtime/README.md) | Ship both commands from uah-core v0.14.0 (`1eafb2de`). |
| 2026-12-18 | 192 | [Runtime integration](RUNTIME-VIEW.md) | Ship v1.24.0 with the shared runtime and #19–21 (`1eaf6b73`). |
| 2026-12-18 | 189 | [MCP discovery](189-mcp-upgrade/README.md) | Share the filtered catalog and defer selected tools in v1.24.0 (`1eaf1231`). |
| 2026-12-17 | 195 | [Interrupted commands](192-runtime-integration/results.md#correctness-and-review) | Keep the first terminal outcome and avoid repeating uncertain effects (core `c0aa057`, UAH `514ffb70`). |
| 2026-12-17 | 194 | [Provider capabilities](192-runtime-integration/results.md#host-side-request-preparation) | Share provider defaults and reuse request input (core `41f51d7`, UAH `2970990f`). |
| 2026-12-17 | 193 | [Session storage](192-runtime-integration/results.md#standalone-and-transport-measurements) | Stream child logs and invalidate stale append positions (core `f5e7751`, UAH `514ffb70`). |
| 2026-12-17 | 188 | [Headless runs](192-runtime-integration/results.md#headless-scripts) | Complete goals and preserve answers when output pipes close (`ed831592`, `eb5646b3`). |
| 2026-12-17 | 187 | [Side questions](192-runtime-integration/results.md#side-conversations) | Keep `/btw` follow-ups in memory and out of history (`2bb6edb3`, `54292892`). |
| 2026-12-17 | 186 | [Background compaction](192-runtime-integration/results.md#background-compaction) | Prepare one opt-in summary and preserve new results (`e40b0d1f`, `604c60e9`). |
| 2026-12-17 | P16 | [Concurrent workers](../design/P16-scale/README.md) | Compared up to 64 workers and fixed duplicate workspace instructions (`1eafcd6c`). |
| 2026-12-17 | P15 | [Streaming](../design/P16-scale/README.md) | Reuse unchanged Markdown rows and avoid copying whole replies (`a23058b9`). |
| 2026-12-17 | P14 | [Idle memory](../design/P16-scale/README.md) | Release prompt references between turns (`070136d1`). |
| 2026-12-17 | P13 | [Operation replay](../design/P16-scale/README.md) | Decode recovery records once in uagent v0.10.1 (`1eaff9c`). |
| 2026-12-17 | P12 | [Allocation pressure](../design/P12-allocations/README.md) | Reuse bounded buffers in uah-core v0.13.0 (`1eafdc1`). |
| 2026-12-17 | P11 | [Per-worker costs](../design/P11-many-instances/README.md) | Release idle input and keep connections reusable (`44636c25`, core `1aad564`). |
| 2026-12-17 | P10 | [Resume timing](192-runtime-integration/results.md#first-visible-answer) | Measured cold and warm starts. Keep connections lazy (`5318bf9c`). |
| 2026-12-17 | P9 | [History paging](192-runtime-integration/results.md#history) | Bound retained pages and borrow lines when scanning (`9e46e67f`). |
| 2026-12-17 | P4 | [Command costs](192-runtime-integration/results.md#command-cost) | Measured sandbox startup and syncs. Keep the durability policy (`4eab06b9`). |
| 2026-12-13 | 185 | [Resume saved reviews](../guide.md#51-resume-a-session) | Open a saved review from the picker or by ID. Released in [v1.22.1](#release-v1221) (1eafae12, merge 16266d95). |
| 2026-12-13 | 184 | [Steady transcript](../guide.md#59-compact-transcript) | Expand live parallel commands. Answers stay in place when work finishes. Released in [v1.22.1](#release-v1221) (1eaf2fb0, merge e998f532). |
| 2026-12-13 | 183 | [Compact transcript](../guide.md#59-compact-transcript) | Click to expand commands and edits, pin the current prompt, or press Ctrl+T for all details. Tested at four terminal sizes. Released in [v1.22.1](#release-v1221) (1eaf50a9, merge 61de5d9e). |
| 2026-12-13 | P3 | Keep resume flat in long sessions | [Checkpoint resume](../design/state.md#checkpoint-resume) cut time to the first request from 213.78 to 40.93 ms. The owner accepted the result above the 40 ms target. Released in [v1.22.0](#release-v1220) (pins 1eafedcf, merge 51ac15b2). |
| 2026-12-13 | 179 | Reclaim managed caches | Preview inactive caches and recheck ownership and budget before explicit removal (local merge dcf92f67, `ledger/179-cache-reclaim`) |
| 2026-12-13 | 170 | Keep prepared context current | Refresh scoped instructions and give children their parent’s applied permissions (local merge 295d6034, `ledger/170-prepared-context`) |
| 2026-12-13 | 178 | Page scrollback | Page earlier runs on demand, search all runs and bound layout memory (local merge 1ba23e54, `ledger/178-scrollback-paging`) |
| 2026-12-12 | 173 | Keep verified tool outcomes | Preserved verified outcomes, late results and notification retries across summaries (local merge 62e52239, `ledger/173-tool-facts`) |
| 2026-12-12 | 172 | Distinguish incomplete reviews | Flag incomplete and unverified reviews, preserve replies and offer strict exits (local merge acf0c8b3, `ledger/172-review-validity`) |
| 2026-12-12 | 180 | Compare upstream contracts | Replayed two sets of eight pinned files offline. Flagged prompt, schema and service tier conflicts. Six wire checks passed. No upstream change adopted. (local merge 3fada2d1, `ledger/180-upstream-review`) |
| 2026-12-12 | 181 | Prepare packages offline | Verified dry-run notes and both package recipes twice on v1.21.0. Missing or swapped archives fail before publication. No release workflow changes. (local merge fa669986, `ledger/181-package-preview`) |
| 2026-12-12 | 171 | Bound optional MCP startup | Optional servers share 250 ms, scoped requests await named tools (local merge b4a0fc27, `ledger/171-mcp-readiness`) |
| 2026-12-12 | 176 | Generate model catalog updates | The pinned tag and approved export reproduce 167 with no model lost. A second run rewrites nothing. The client version remains a proposal ([refresh](../../internal/models/README.md#refresh-the-bundled-catalog)) (local merge 292e221a, `ledger/176-model-generator`) |
| 2026-12-12 | 175 | Account for session disk use | `uah sessions du` measures each session by category without opening the index. It identified 105.3 MiB in legacy caches and left 2,069 fixture paths unchanged. The median scan took 42 ms. (local merge 1e3a24cc, `ledger/175-session-disk`) |
| 2026-12-12 | 177 | Pin Memoria consistently | The local wrapper and managed action both use 0.9.2. A mismatched executable stops before review or check (local merge faee39c9, `ledger/177-memoria-pin`) |
| 2026-12-12 | 174 | Highlight streaming code once | Reuse completed rows and defer syntax colors to fence closure or the final message. Same final screen, 2,012 to 147 ms of drawing at 30 fps (local merge 3f284c27, `ledger/174-stream-highlighting`) |
| 2026-12-12 | 182 | Remove accidental test dependencies | Path, proxy, timer and network checks isolated. All 57 fixtures in the dry run. Test results stay uncached (local merge 2a3ce8c0, `ledger/182-test-dependencies`) |
| 2026-12-12 | 169 | Show images in the transcript | Thumbnails of pasted images above the prompt and previews under your messages, in kitty, Ghostty and iTerm2 3.6+; released in v1.21.0 ([record](../design/inline-images.md)) |
| 2026-12-12 | 167 | GPT-6.3 Astra and Codex 0.177 | gpt-6.3-astra listed and the default, persistent mode; released in v1.21.0 ([record](../design/gpt-6-3.md), [design](../design/persistent-mode.md)) |
| 2026-12-12 | 166 | Review with instructions, and a session to continue | Instructions with any review target, findings kept for the session that continues; released in v1.21.0 ([design](../design/review.md)) |
| 2026-12-04 | 164 | Compaction quality after many rounds | Today's compaction plus an 8,000-token ledger, best on real sessions; released in v1.19.0 ([results](../design/compaction-quality/README.md), [design](../design/compaction-strategies.md)) |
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

### Release v1.24.3

19 December 2026 · [Release notes and benchmarks](https://github.com/viktordanov/uah/releases/tag/v1.24.3) · [Tagged commit `1eafe3d1`](https://github.com/viktordanov/uah/commit/1eafe3d1c9859e4ab12867ed082fb15f167059c5) · [Core v0.16.0](https://github.com/viktordanov/uah-core/releases/tag/v0.16.0) at [`1eafb929`](https://github.com/viktordanov/uah-core/commit/1eafb9292b94a82a1a8c02e9d0a6bc54fdaddade)

`/rename` names sessions and `uah sessions prune --scratch` empties the scratch of idle sessions. On macOS the session log and core's capture files sync with write barriers, so a power loss or kernel panic can lose a session's last records. Sandboxed fish commands start from a per-session snapshot of the configuration, and every subagent gets its parent's tools. A session's `bin` directory stays read-only inside writable roots. [Four interleaved rounds](P20-baseline/README.md#release-v1243-compared-with-the-baseline) compared the release sources `1eaf969f` with the P20 baseline `1eaf6ffe`: eight `/bin/sh` commands took 204.8 → 68.8 ms, eight fish commands 237.7 → 74.3 ms and a cited streaming frame 0.523 → 0.054 ms. Idle live heap fell from 3.78 to 2.13 MiB.

- Core v0.16.0 was already published and pinned (`1eafaa1c`). The Go proxy returned it at `1eafb929`. The module had no replace lines and no separate `uagent` dependency.
- The comparison took 6 min 37 s. The release commit passed the build and the uncached race suite (60 packages) in 3 min 5 s. Both lint targets passed with CI's golangci-lint v2.15.0, as did 45 documentation checks and the merge check. The four local archives took 33 s, and the host binary reported v1.24.3.
- UAH passed [CI](https://github.com/viktordanov/uah/actions/runs/50403880686) (5 min 44 s) and [Memoria on main](https://github.com/viktordanov/uah/actions/runs/50403880724) (16 s) without reruns, followed by [Release assets](https://github.com/viktordanov/uah/actions/runs/50404792249) (2 min 51 s) and [Memoria on the tag](https://github.com/viktordanov/uah/actions/runs/50404792230) (16 s). The release did not change agentbench. The Go proxy returned the tagged application commit. The public Mac binary used Go 1.27.4 and the rehearsal used Go 1.27.5 with identical module versions.
- The published notes matched the draft. All four archives matched their SHA-256 files and GitHub digests. Verification and distribution took 2 min 45 s after the archive workflow. [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eafb9143df77da4f940bbf65067e7c4772be619) passed strict audit, upgrade and test. Arch built `uah-bin 1.24.3-1` on x86-64, and its binary matched the published download. At handoff only `PKGBUILD` and `.SRCINFO` were staged on `minima` for the [maintainer’s signature](../releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push).

### Performance integration for v1.24.2

The application work followed `ledger/P17-resume` → `ledger/P18-workers` → `ledger/P19-storage`. The library work followed `ledger/P18-core` into uah-core v0.15.2. Early integration tests used a temporary module override. The [release](#release-v1242) pins the public module.

#### P17 · Session loading and history reuse

**Intent.** Speed up `uah resume` and reduce repeated history work across many simultaneous instances. Benchmark disk access, indexing and memory mapping across the stores UAH uses. Favor simpler maintenance and easy upgrades for existing installations.

**Progress.**
- 2026-12-18 · [Measurements and decisions](../design/P17-resume/README.md). Local branch `ledger/P17-resume` builds on `1eaf773b0`. The fork check (`1eaffeb4`), prompt reader (`1eaf7221`) and targeted resume (`1eaf538a`) keep the existing file formats and SQLite schema. Twelve paired virtual terminal trials measured 142 → 95 ms to the picker and 264 → 52 ms directly to a transcript.
- Parallel studies covered history reconstruction, struct layout and worker memory. Keep the idle cache limit. The P17 trial kept core unchanged.
- 2026-12-18 · Detached tmux reproduced the wait before any session was selected. The picker now accepts a filter immediately (`1eaf79ff`). With one changed run and a two-second SQLite writer lock, listing from the files (`1eaffbd9`) cut the median wait for rows from 2.15 s to 360 ms in four synthetic pairs. A missing index still needs a rebuild. The [picker measurements](../design/P17-resume/README.md#waiting-for-the-picker) also cover concurrent launches.
- 2026-12-18 · [Clearable picker cache](../design/P17-resume/README.md#skipping-unchanged-hidden-entries) at `1eafb9d73`. On synthetic libraries the first tmux wait fell from 266 to 197 ms. Four warm pickers used 46% less CPU. Simultaneous rebuilds and an all-visible library cost more. The full race suite, build, vet, both lint targets and documentation checks passed locally. P18 tested verified prefix reuse with idle eviction.

#### P18 · Concurrent turns and history costs

[Measurements](P18-workers/README.md)

**Intent.** Reduce the CPU and memory needed to run many UAH instances. Measure request encoding, history replay and SQLite indexing. Keep the two projects easy to update. Make regressions easy to spot and discard changes that do not justify their complexity.

**Progress.**
- 2026-12-18 · Local trials on `ledger/P18-workers` from P17 at `1eafdfa0` and `ledger/P18-core` from core v0.15.1. Separate branches test encoding, replay and indexing. Compare identical synthetic inputs with 8, 16 and 32 processes.
- 2026-12-18 · `1eaf4794` adds an opt-in comparison for concurrent turns. The eight-worker control varied by 2% in CPU and 4% in follow-up time.
- 2026-12-18 · Batched SQLite writes (`1eaf9be2`) cut the picker wait from 382 to 65 ms after 100 timestamps changed. Core `1eaf690` reduced uncached history allocation by 32%. The first encoder prototype regressed during active turns. The [study](P18-workers/README.md) tracks the controls and corrections.
- 2026-12-18 · Core `1eafca1` restored normal caching after idle. The corrected 64-call chain allocated 1.34% more than stock. At 32 workers the [follow-up peak](P18-workers/README.md#matched-websocket-runs) fell by 177 MiB. The trial used a local module override.
- 2026-12-18 · Core review found two issues after idle. Commit `1eaf1fa` keeps the cache clear if an edited prefix misses and shares already encoded reasoning and suffix bytes during full replay. The recheck had no findings.

#### P19 · Filesystem checks and session queries

**Intent.** Measure the file checks and SQLite plans on warm opens. Keep session files authoritative across concurrent writers and retain compatibility with existing version 3 databases.

**Progress.**
- 2026-12-18 · [Measurements and controls](P19-storage/README.md). UAH `1eafd60b` adds a covering index, scans summaries relative to one directory handle and reads listings in index order. Opening an unchanged 4,226-run library allocated 2.99 → 1.47 MiB. On long prompts the picker took 74 → 59 ms. A full rebuild cost about 11 ms more.
- 2026-12-18 · Review corrections `1eafa2fb` and `1eaf2f0a` preserve the session selected by `--last` on tied activity, check timestamps in UTC and return startup errors after the picker closes. The regression tests failed on the previous code and passed after the fixes.

### Release v1.24.2

18 December 2026 · [Release notes and all benchmarks](https://github.com/viktordanov/uah/releases/tag/v1.24.2) · [Tagged commit `1eafb89e`](https://github.com/viktordanov/uah/commit/1eafb89ed82b49d1c435f1f794ffb69a6305ca43) · [Core v0.15.2](https://github.com/viktordanov/uah-core/releases/tag/v0.15.2) at [`1eaf1fa`](https://github.com/viktordanov/uah-core/commit/1eaf1faf2ed4e52abd0400e6e380670e5d9791a5)

Cache previews and deletions explicitly release their locks before closing a file descriptor. The picker accepts a filter during startup. The transcript can fold finished runs, and Auto tracks which messages and answers came from the user. [Six alternating pairs](P19-storage/README.md#compared-with-v1240) compared the release sources with v1.24.0 on a warm 2,000-run fixture. Loading the picker took 19.66 → 10.40 ms and finding a session by ID took 18.65 → 3.60 ms. The [terminal](../design/P17-resume/README.md), [concurrent workers](P18-workers/README.md) and [SQLite](P19-storage/README.md) studies have separate baselines.

- Core passed local checks and both builds in 38 s, then [CI](https://github.com/viktordanov/uah-core/actions/runs/50356627636) (2 min 22 s) and [Release](https://github.com/viktordanov/uah-core/actions/runs/50357143495) (2 min 19 s). The public Go module matched the tagged commit. All four archives contained the two binaries and license files.
- With the public pin, a fresh clone built and passed 59 test packages in 3 min 10 s. The release commit passed the build, uncached race suite and vet in 3 min 57 s. Both lint targets, 44 documentation checks, storage benchmarks and the scoped review passed. The four local archives took 28 s in parallel. The host binary reported v1.24.2.
- UAH passed [CI](https://github.com/viktordanov/uah/actions/runs/50361596938) (4 min 38 s) and [Memoria on main](https://github.com/viktordanov/uah/actions/runs/50361597038) (11 s), followed by [Release assets](https://github.com/viktordanov/uah/actions/runs/50362514287) (3 min 17 s) and [Memoria on the tag](https://github.com/viktordanov/uah/actions/runs/50362514400) (12 s). The [initial Linux test](https://github.com/viktordanov/uah/actions/runs/50359193484/job/155356488678) saw a busy lock on an immediate second pass. Holding a duplicate descriptor reproduced that failure. Five race-enabled runs of the lock and ownership checks passed after the fix. CI ran on the new commit without rerunning the failed job. The release did not change agentbench. The Go proxy returned the tagged application commit with core v0.15.2. The public Mac binary used Go 1.27.4 and the rehearsal used Go 1.27.5 with identical module versions and build flags.
- Both published notes matched their drafts. All eight release archives matched the SHA-256 files and GitHub digests. Verification and distribution took 1 min 39 s after the UAH archive workflow. [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf403d80dfb9e339a9819edae864f71a3e6f74) passed strict audit, upgrade and test. The installed macOS binary refused a concurrent cleanup and accepted three immediate previews after the lock was released. Arch built `uah-bin 1.24.2-1` on x86-64. Both binaries matched the published downloads. At handoff only `PKGBUILD` and `.SRCINFO` were staged on `minima` for the [maintainer’s signature](../releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push).

### Release v1.24.1

18 December 2026 · [Computer Use scripting](https://github.com/viktordanov/uah/releases/tag/v1.24.1) · [Tagged commit `1eaffb09`](https://github.com/viktordanov/uah/commit/1eaffb092b175a32f7fa58ed4edeb7cb69676684)

The agent gets guidance on checking one item before repeating desktop steps. Auto distinguishes the built-in bridge from wrappers. The [prompt patch](https://github.com/viktordanov/uah/commit/1eaf155334a85b1282c8c7ecdef82a7e41fa5d70) keeps the permission checks and uah-core v0.14.0 unchanged.

- The scoped review found no issues. The race suite passed 59 packages in 3 min 44 s. A simulated desktop completed four inspections with one script review and one app prompt. Separate runs stopped on refusal and on a mismatch.
- [CI](https://github.com/viktordanov/uah/actions/runs/50194738971) took 4 min 46 s. [Release assets](https://github.com/viktordanov/uah/actions/runs/50195563724) took 2 min 53 s. Both Memoria checks passed on [main](https://github.com/viktordanov/uah/actions/runs/50194738920) and the [tag](https://github.com/viktordanov/uah/actions/runs/50195563619). No workflow needed a rerun.
- The Go proxy resolved the tag to the tested commit. All four archives matched their SHA-256 files and GitHub digests. The published builds used Go 1.27.4 and the rehearsal used 1.27.5, with matching modules and build flags.
- Verification and distribution took 1 min 56 s after the archive workflow. [Homebrew](https://github.com/viktordanov/homebrew-tap/commit/1eaf6be9b56cc4641cd0efa9cef09437f2bd3624) passed strict audit, upgrade and test. The installed Mac CLI passed a headless tool call. Arch built `uah-bin 1.24.1-1` on x86-64. Both binaries matched the published downloads. At handoff only `PKGBUILD` and `.SRCINFO` were staged on `minima` for the [maintainer’s signature](../releasing-packages.md#3-build-on-arch-and-hand-off-the-signed-aur-push).

### Release v1.24.0

18 December 2026 · [Release notes and benchmarks](https://github.com/viktordanov/uah/releases/tag/v1.24.0) · [Checks and distribution](192-runtime-integration/release-checks.md#application-release) · [Runtime view](RUNTIME-VIEW.md)

#### 196 · One reusable runtime

[uah-core v0.14.0](https://github.com/viktordanov/uah-core/releases/tag/v0.14.0) owns the supervisor, runner and shared provider defaults. [uagent](https://github.com/viktordanov/uagent) ends at v0.10.1. The [migration guide](196-runtime/README.md) records the six review cases, import paths and binding workflow.

#### 192 · Runtime integration for v1.24

[UAH v1.24.0](https://github.com/viktordanov/uah/releases/tag/v1.24.0) combines bounded browsing, memory-only side conversations, optional background summaries and headless changes with [#19](https://github.com/viktordanov/uah/pull/19), [#20](https://github.com/viktordanov/uah/pull/20) and [#21](https://github.com/viktordanov/uah/pull/21). The [measurements](192-runtime-integration/README.md) retain separate baselines for the application, the library and concurrent workers.

#### 189 · MCP, skills and plugin hooks

[Opt-in discovery](189-mcp-upgrade/README.md) and connection handling shipped with the SDK upgrade. Direct calls remain the default. Grouped skills remain research. Plugins and MCP background jobs were excluded.

### Release v1.23.3

17 December 2026 · Two more of Tsvetomir Bonev's Computer Use PRs. [PR #17](https://github.com/viktordanov/uah/pull/17) lets a foreground script call `computer_use` through `uah tool`. The first desktop action of a command asks, even in yolo mode. Background shells and subagents get no access. `/clear` ends a command's access and holds back its late output. Seven review rounds took the findings from 7 to 0. After round 3 the PR dropped its hold on model wakes during consent (−1,098 lines), and round 6's lookalike findings led to a structural progress mark in place of text matching. A saved `/clear` that can't be verified now stops the request instead of sending the full history. [PR #18](https://github.com/viktordanov/uah/pull/18) retries a read once after the plugin's idle reset, never input. It disables the MCP SDK's automatic multi-round-trip resend, ties each permission form to its own attempt, and gives declines, withdrawn prompts and startup failures their own messages. Three rounds took it from 3 findings to 0. The release also groups every tool call from one table (`state/tools.go`) and packages with macOS's own tar.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah v1.23.3](https://github.com/viktordanov/uah/releases/tag/v1.23.3) | [`1eaf6ca26451`](https://github.com/viktordanov/uah/commit/1eaf6ca26451651918c9e21a07a857e32be75fbb) | [CI 49923814253](https://github.com/viktordanov/uah/actions/runs/49923814253) · [Memoria 49923814597](https://github.com/viktordanov/uah/actions/runs/49923814597) | [Assets 49924896860](https://github.com/viktordanov/uah/actions/runs/49924896860) · [Memoria 49924896814](https://github.com/viktordanov/uah/actions/runs/49924896814) |

**Results**
- All four workflows passed on the first attempt.
- The Go proxy resolved the tag.
- All four archives passed SHA-256 verification.
- The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eafb91731fe096ec948db6058c558ca64ab1bad) passed strict audit, upgrade and test.
- The x86_64 Arch build passed. The AUR files for 1.23.3-1 were staged on `minima` for the maintainer to sign.
- The local packaging dry run used macOS's own tar for the first time, and the unpacked darwin binary printed `v1.23.3`. A full race run with `GOCACHE` under `/tmp` failed one sandbox test, as expected. It passed with the default cache.
- OpenAI's `cyber_policy` filter stopped the gpt-6.3-astra review of #18 round 3 and #17 round 7. Claude reviewed those two rounds instead, with the owner's approval.

### Release v1.23.2

16 December 2026 · Applied edits, advisor calls and agent actions (subagent spawns, messages, waits, closes and resumes) join the compact groups, each behind its own `[transcript]` switch and `/config` row: `group_edits`, `group_advisor`, `group_agents`, all on by default. A click keeps a group's header on its row, so a second click closes it; an opened group that runs past the bottom scrolls into view, up to its header at the top, and open rows sit two columns further in. The v1.23.1 tuck under updates was reverted on the owner's feedback: a blank line and column 2 again. The new-settings notice got its own level (a ✦ and the table in the accent, the rest gray, at most 96 columns), `/config` marks new settings and no longer changes height, and `SEND` reads a long message from the call's full arguments instead of showing cut JSON.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah v1.23.2](https://github.com/viktordanov/uah/releases/tag/v1.23.2) | [`1eafb84fcfc8`](https://github.com/viktordanov/uah/commit/1eafb84fcfc8a50373e57a3de80e969fbec6207c) | [CI 49813808908](https://github.com/viktordanov/uah/actions/runs/49813808908) · [Memoria 49813809346](https://github.com/viktordanov/uah/actions/runs/49813809346) | [Assets 49815009449](https://github.com/viktordanov/uah/actions/runs/49815009449) · [Memoria 49815009482](https://github.com/viktordanov/uah/actions/runs/49815009482) |

**Results**
- All four workflows passed on the first attempt.
- The Go proxy resolved the tag.
- All four archives passed SHA-256 verification.
- The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eaf43fc7226e51956412bf8d57474c77bf45d36) passed strict audit, upgrade and test.
- The x86_64 Arch build passed. The AUR files for 1.23.2-1 were staged on `minima` for the maintainer to sign.
- The owner checked the groups, the notice and `/config` in an isolated tmux demo against a scripted model before the release. The local packaging dry run was again a darwin build with the release flags, since `gtar` is not installed.

### Release v1.23.1

16 December 2026 · [Tsvetomir Bonev's PR #16](https://github.com/viktordanov/uah/pull/16) makes Computer Use ask for permission when Codex already has a saved approval for the app. The REPL now runs with an empty home, so Codex's saved grant cannot answer the form before uah sees it. A success without a verified form discards the result and stops Computer Use for the run. Two review rounds took the findings from 3 to 0.

The same release folds auto-approved calls into compact groups and places a folded group directly under the update before it.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah v1.23.1](https://github.com/viktordanov/uah/releases/tag/v1.23.1) | [`1eafc6c77ae4`](https://github.com/viktordanov/uah/commit/1eafc6c77ae4244ba743ce9e3538e43208011a32) | [CI 49797768849](https://github.com/viktordanov/uah/actions/runs/49797768849) · [Memoria 49797768904](https://github.com/viktordanov/uah/actions/runs/49797768904) | [Assets 49798697681](https://github.com/viktordanov/uah/actions/runs/49798697681) · [Memoria 49798697797](https://github.com/viktordanov/uah/actions/runs/49798697797) |

**Results**
- All four workflows passed on the first attempt. On the PR head before the fixes, one `test` job timed out in `TestSession_SteerQueued`, and a single rerun passed.
- The Go proxy resolved the tag to the tested commit.
- All four archives passed SHA-256 verification.
- The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eaf81ea14758b7282e5076d2e42ce713a91adcc) passed strict audit, upgrade and test.
- The x86_64 Arch build passed. The AUR files for 1.23.1-1 were staged on `minima` for the maintainer to sign.

**Local race suite**
- It needs a canonical `TMPDIR`, and a build cache outside `/tmp`: `TestWrapSeatbeltGoBuild` fails when `GOCACHE` is under `/tmp`.
- The local packaging dry run was replaced by cross-builds of the four targets, because `gtar` is not installed.

### Release v1.23.0

15 December 2026 · [Tsvetomir Bonev's PR #15](https://github.com/viktordanov/uah/pull/15) adds opt-in `uah --computer-use` for the macOS TUI. It also hardens every approval prompt:
- keys count only after the prompt is drawn;
- a replacing prompt needs confirmation;
- long approvals page.

Eight review rounds took the findings from 8 to 0. The same release carries the compact view's tool grouping and the effort menu fixes from `main`.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah v1.23.0](https://github.com/viktordanov/uah/releases/tag/v1.23.0) | [`1eaf76382cae`](https://github.com/viktordanov/uah/commit/1eaf76382cae1a66baf74a17a9ae543225b5924d) | [CI 49616379122](https://github.com/viktordanov/uah/actions/runs/49616379122) · [Memoria 49616379105](https://github.com/viktordanov/uah/actions/runs/49616379105) | [Assets 49617445284](https://github.com/viktordanov/uah/actions/runs/49617445284) · [Memoria 49617445027](https://github.com/viktordanov/uah/actions/runs/49617445027) |

**Results**
- All four workflows passed on the first attempt.
- The Go proxy resolved the tag to the tested commit.
- All four archives passed SHA-256 verification.
- The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eaf1eecc667709afea9dbd2e50790dad3df4c8f) passed strict audit, upgrade and test.
- The x86_64 Arch build passed. The maintainer signed and pushed 1.23.0-1 (`1eaf4b7`).

**Local race suite**
- It needs a canonical `TMPDIR`. With macOS's `/var/folders` path, nine path tests fail on this release and on `main` alike.
- The local packaging dry run was replaced by cross-builds of the four targets, because `gtar` is not installed.

### Release v1.22.2

13 December 2026 · [Mark Wotton’s PR #14](https://github.com/viktordanov/uah/pull/14) lets summaries and the advisor retry oversized requests on llama.cpp. uah recognizes an overflow reported only by error type and ignores malformed or out-of-range token counts. In the regression test, a 288,800-token request against a 102,400-token window cut the estimated history budget from 96,000 to 27,231 tokens. With no usable counts the budget fell to 72,000.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah v1.22.2](https://github.com/viktordanov/uah/releases/tag/v1.22.2) | [`1eaf825cacc2`](https://github.com/viktordanov/uah/commit/1eaf825cacc2994bc1b558ae56d7473498515c1e) | [CI 49151774574](https://github.com/viktordanov/uah/actions/runs/49151774574) · [Memoria 49151774569](https://github.com/viktordanov/uah/actions/runs/49151774569) | [Assets 49152409645](https://github.com/viktordanov/uah/actions/runs/49152409645) · [Memoria 49152409642](https://github.com/viktordanov/uah/actions/runs/49152409642) |

All four workflows passed on the first attempt. The Go proxy resolved the tag to the tested commit. All four archives passed SHA-256 verification. The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eafa668b509f787b13dd4466541b94166e2e40e) passed strict audit, upgrade and test. The x86_64 Arch build passed. The maintainer signed and pushed 1.22.2-1 (`1eaf8a9`).

### Release v1.22.1

13 December 2026 · All four workflows passed on the first attempt. The Go proxy resolved the tag to the tested commit. All four archives passed SHA-256 verification. The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eaf937aa730a609c453f3d26e660e05e5527f83) passed strict audit, upgrade and test. The x86_64 Arch build passed. The maintainer signed and pushed 1.22.1-1 (`1eaf8a7b`), which superseded the staged 1.22.0 update.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah v1.22.1](https://github.com/viktordanov/uah/releases/tag/v1.22.1) | [`1eaf7762f27a`](https://github.com/viktordanov/uah/commit/1eaf7762f27a8bda2134c9cd99499aa0bcb6f199) | [CI 49136924356](https://github.com/viktordanov/uah/actions/runs/49136924356) · [Memoria 49136924366](https://github.com/viktordanov/uah/actions/runs/49136924366) | [Assets 49137485930](https://github.com/viktordanov/uah/actions/runs/49137485930) · [Memoria 49137485945](https://github.com/viktordanov/uah/actions/runs/49137485945) |

On 7,200 generated runs with a cold search index, the session picker opened in 0.53s instead of 10.70s. Opening a review by ID took 0.72s instead of 10.28s. In terminal tests, expanding a group showed seven parallel commands as they finished out of order. The reply stayed on the same row when the turn ended.

### Release v1.22.0

13 December 2026 · All four uah archives passed SHA-256 verification. The [Homebrew formula](https://github.com/viktordanov/homebrew-tap/commit/1eafc13241b1803ccee2688520fef081ee8ca1dc) passed audit, upgrade and test. The x86_64 Arch build passed. Both package recipes matched the offline preview. The AUR changes were staged for signing.

| Release | Commit | Main | Tag |
| --- | --- | --- | --- |
| [uah-core v0.12.0](https://github.com/viktordanov/uah-core/releases/tag/v0.12.0) | [`1eaf140963fc`](https://github.com/viktordanov/uah-core/commit/1eaf140963fc6d7f414c486927c36ccb86fc79c3) | [CI 49095066847](https://github.com/viktordanov/uah-core/actions/runs/49095066847) | [Release 49095272243](https://github.com/viktordanov/uah-core/actions/runs/49095272243) |
| [uagent v0.10.0](https://github.com/viktordanov/uagent/releases/tag/v0.10.0) | [`1eaf7fe3347c`](https://github.com/viktordanov/uagent/commit/1eaf7fe3347c0c31319216f0e01b4df4176cfb03) | [CI 49095191202](https://github.com/viktordanov/uagent/actions/runs/49095191202) · [Memoria 49095191093](https://github.com/viktordanov/uagent/actions/runs/49095191093) | [Memoria 49095298668](https://github.com/viktordanov/uagent/actions/runs/49095298668) |
| [uah v1.22.0](https://github.com/viktordanov/uah/releases/tag/v1.22.0) | [`1eafe685c3f8`](https://github.com/viktordanov/uah/commit/1eafe685c3f8c08ede519417acde4b76b6bed298) | [CI 49100283825](https://github.com/viktordanov/uah/actions/runs/49100283825) · [Memoria 49100283840](https://github.com/viktordanov/uah/actions/runs/49100283840) | [Assets 49100859963](https://github.com/viktordanov/uah/actions/runs/49100859963) · [Memoria 49100860028](https://github.com/viktordanov/uah/actions/runs/49100860028) |

On `1eaf5d3b`, [agentbench 49098504454](https://github.com/viktordanov/uah/actions/runs/49098504454) and [Memoria 49098504512](https://github.com/viktordanov/uah/actions/runs/49098504512) passed. [CI 49098504483](https://github.com/viktordanov/uah/actions/runs/49098504483) failed because the shell wait test relied on long log paths. The test now fills the result with command text. Fresh CI passed on the tagged commit.

On [10,002 records](../design/state.md#checkpoint-resume), checkpoint resume cut median time to the first request from 213.78 to 40.93 ms and first-turn allocations from 189.60 to 11.25 MiB. Before pinning, the same comparison measured 237.87 → 43.60 ms and 194.66 → 11.28 MiB. Both missed 40 ms. The two paths sent the same 226 inputs.
