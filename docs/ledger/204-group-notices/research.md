# 204 · Group worktree notices and context updates

## Summary

**Group the worktree notices per resume and the context messages per sequence of related updates.** UAH checks each saved grant once on open. Seven failed checks took 14 rows at 80 columns. Nine kept and two dropped took 22. In both tests the next submission added **one** permission update when the effective roots changed and **none** when the roots were already writable.

The closest matching context line is `uah sent the model context (N KB)`. With no grants, four different context corrections produced four of those lines. Two skill mentions produced two more. Replay showed all six again. These checks show how bursts arise. The reported burst remains unattributed. [Synthetic check](#reproduce-the-check) · Research only.

## What must be done

**Recommendation.** Use one expandable row per group. Keep the warning and count visible even when collapsed. The owner can choose to preview the first two affected worktree names on a second line. Full paths inline would bring back most of the wrapping. This is a **medium UAH change** in session event metadata, TUI state, rendering and tests. The smaller first step is the resume group alone. Keep the existing permission checks and core protocol.

Proposed compact rows for the two resumes and a separate four-message burst, respectively, at 80 columns.

```text
! ▸ Worktree write grants · 7 not restored
! ▸ Worktree write grants · 2 not restored · 9 kept
  ▸ 4 context updates · workspace, permissions, instructions ×2
```

Use the warning color and `!` whenever a grant fails to restore. Mute the kept count. A kept-only batch can read `▸ 9 worktree write grants kept`. At 48 columns, use `! ▸ 2 grants not restored · 9 kept` and `▸ 4 context updates · permissions included`. Count updates in order of first appearance. Two directory updates need not represent two files.

Click the summary to expand just that group. Follow tool groups for click versus drag, scrolling to reveal the new rows and keeping the header in view. This interaction exists for tool groups today (`internal/tui/bubble/mouse.go:37–56`, `internal/tui/state/toolgroups.go:509–547`, `internal/tui/bubble/toolgroups_internal_test.go:109–193`).

**Ctrl+T** and `/details` already toggle the detailed transcript. Keep every result there, in sidecar order, with safely escaped full paths. In the proposed details view the last four entries of the mixed case read as follows.

```text
  kept          /work/demo/repository-worktrees/ledger-204-branch-08
! not restored  /work/demo/repository-worktrees/ledger-204-branch-09
  kept          /work/demo/repository-worktrees/ledger-204-branch-10
! not restored  /work/demo/repository-worktrees/ledger-204-branch-11
```

Show each update's topic and size in order, for example `workspace 0.3 KB`, `permissions 0.8 KB`, `instructions under …/api 0.4 KB` and `instructions under …/docs 0.4 KB`. Use the full scope in details. Keep instruction bodies and hidden developer text out of the transcript. Today both views use the same notice text (`internal/tui/bubble/keys.go:207–208`, `internal/tui/state/commands.go:58`, `internal/tui/render/items.go:191–214`).

1. [Why the lines appear](#two-sources-and-one-connection)
2. [Where grouping is safe](#grouping-boundaries)
3. [Reproduction and checks](#reproduce-the-check)

## Two sources and one connection

Source references use `viktordanov/uah@1eaf7d44` and `viktordanov/uah-core@v0.16.0` (`go.mod:27`).

**At open.** A patch outside the writable roots or an escalated command can add a sibling worktree in workspace-write mode. The root session shares grants with children, reports each new grant immediately and persists only worktree grants. Explicit approvals stay local to the session (`internal/engine/embedded/patchtool.go:239–275`, `internal/engine/embedded/grants.go:12–48`, `internal/engine/embedded/sandboxtool.go:232`, `internal/agents/manager.go:276–293`, `internal/session/grants.go:45–59`).

`Open` reserves buffer space and walks the saved list in order. `Keep` silently checks the grant type, resolved directory, permitted location, exact root and same repository. Each result gets a fresh `session.Notice`, info for kept and warning for dropped. UAH rewrites the sidecar with survivors when needed. A failed rewrite warns separately. A shared child skips this loop (`internal/session/session.go:257–273,296–333`, `internal/session/grants.go:19–42`, `internal/sandbox/grants.go:86–139,238–245`, `internal/sandbox/worktree.go:51–72`).

**“Not restored” describes the check.** The current failure text always says the path is no longer a worktree. Even a duplicate can fail while the first grant still covers that directory. A kept grant also cannot override read-only mode or a protected path (`internal/session/grants.go:67–69`, `internal/sandbox/grants.go:122–129`, `internal/engine/embedded/tools.go:407–451`, `probe204_test.go.txt:141–146`).

**At model input.** Preparation compares the last recorded facts with current facts on a new run or a live user steer. A fresh baseline or clear gets its own message. Only an effective change in the permission fingerprint triggers the ordinary `permissions` correction. It covers mode, active sandbox, network, accepted additional roots and read-only paths together. Grant counts alone cannot predict it. A live request can get interim guidance without recording another developer input (`internal/engine/embedded/store.go:125–162`, `internal/engine/embedded/prepare.go:23–40,56–105,127–169,222–228`, `internal/engine/embedded/tools.go:407–451`, `internal/engine/embedded/mode.go:118–165`, `internal/engine/embedded/adapter.go:197–198`).

**Why several identical-looking lines appear.** Core decodes each accepted developer input into a separate event (`run/harness/decode.go:243–249`). The reducer skips the empty marker, recognizes goal, agent, shell and persistent messages, and labels a baseline separately, including the legacy user form. Every remaining developer input gets the generic size line, keyed by message ID (`internal/tui/state/runevents.go:39–80,133–157`).

| Possible source | When it appears | UAH source |
| --- | --- | --- |
| Workspace | Active workspace, Git root, Git directory, branch or detached revision changed. Removing a sibling alone leaves this identity intact. | `internal/contextprep/workspace.go:48–89`, `internal/engine/embedded/prepare.go:30–32,96` |
| Instructions | Changed or withdrawn project rules, one correction per changed directory, or project and task checks including failure and recovery. Explicit task paths and previously seen scopes can both contribute. | `internal/contextprep/updates.go:11–58,80–95`, `internal/engine/embedded/rules.go:366–418,426–504` |
| Other developer text | Each loaded `$skill`, a fork's scratch-directory note, a running review reminder or an unrecognized live injection can reach the same fallback. | `internal/engine/embedded/mentions.go:33–45,63–83`, `internal/engine/embedded/store.go:156–160`, `internal/session/runs.go:27–32`, `internal/session/inject.go:47–64` |
| Saved history | The TUI replays earlier events before consuming the newly opened stream. A familiar line can reappear without another model call. | `internal/tui/bubble/model.go:441–456`, `internal/tui/state/historypage.go:46–78` |

A patch refusal can also contain instruction updates in a **tool result**. Its presence there alone creates no developer row (`internal/engine/embedded/patchrules.go:147–182`).

## Grouping boundaries

1. **One open.** Mark individual restore notices at their source with an optional, nonserialized marker and ordinal. Group only that sequence, including interleaved outcomes. Keep singletons, newly acquired grants, sidecar errors, approvals and other warnings separate. A sequence can span 16 ms event batches. Avoid matching English or using elapsed time (`internal/session/events.go:99–108`, `internal/tui/bubble/events.go:24–45`, `internal/tui/state/reduce.go:187–198`).
2. **One uninterrupted sequence of recognized corrections.** Classify developer events before the fallback using the prepared ID marker and `contextprep.Topic`. Share the marker through a helper without importing the embedded engine into the TUI. Count messages even if two sizes match. Keep permissions explicit. Leave check results, withdrawals, baselines and unknowns separate. If skill mentions also need grouping, give consecutive recognized skill loads their own label, such as `2 skills loaded · Ctrl+T details`. End at another event, input, turn, run, page, agent, clear or rewind. A user echo can update an existing item without appending one (`internal/engine/embedded/snapshot.go:25–45,139–161`, `internal/engine/embedded/agent.go:141–158`, `internal/tui/state/runevents.go:28–59`).
3. **Display only.** Preserve each item, key and order. Render the compact summary on the first member and hide the rest only in compact mode. Keep grant warnings outside routine tool groups and run folds. A finished run with tool calls can already fold developer rows. Respect that fold and restore the individual rows in details. Update visibility, item versions and cached heights together, including after paging or a cut (`internal/tui/state/items.go:171–223,239–279`, `internal/tui/state/runfolds.go:44–59,141–162`, `internal/tui/state/backtrack.go:225–263`, `internal/tui/render/layout_cache.go:121–145,194–202`, `internal/tui/state/historyarchive.go:149–161`).

Changing inputs would affect rewind and which updates survive compaction (`internal/engine/embedded/rewind.go:80–115`, `internal/contextprep/updates.go:137–177`). Changing event counts would alter headless output. A [CLI check](stream204_test.go.txt) with two notices, two identical developer texts with distinct IDs and a user message left five JSONL records, including both `developer_message` IDs and bodies. `sessions show` summarized both developer entries in bytes while its JSON message list held only the user text (`cmd/uah/stream.go:32–54,140–146`, core `run/stream/serialization.go:201–202`, `cmd/uah/sessions.go:238–252,286–301`). Leave those paths unchanged.

## Reproduce the check

[Go probe](probe204_test.go.txt) on macOS arm64, Go 1.27.5, 2026-12-22. It seeds a disposable sidecar, opens real sessions against real linked Git worktrees and a loopback fake provider, removes the selected checkouts, then reopens and submits. For rendering only it replaces the parent with `/work/demo/repository-worktrees` and uses `ledger-204-branch-01` style names. Counts below cover the grant rows alone with `SessionOpened`, the Amber theme and a one-line composer (`probe204_test.go.txt:26–107`).

| Saved order | Rows at 48 / 80 / 120 columns | Visible at 80×24 | Grants left | New permission inputs outside / inside implicit roots |
| --- | ---: | ---: | ---: | ---: |
| 7 dropped | 28 / 14 / 14 | 14 | 0 | 1 / 0 |
| 8 kept, 1 dropped, 1 kept, 1 dropped | 44 / 22 / 22 | 19 | 9 | 1 / 0 |

Both passes matched the event order. Outside implicit roots the provider's new developer text matched the permission event and the Bash definition kept only surviving sibling paths. Under `/tmp` the same notices appeared without changing the model input's developer messages. On the next unchanged reopen, UAH issued no new correction and repeated no dropped warning. Saved runs contained no grant notices (`internal/sandbox/sandbox.go:114–145`, `probe204_test.go.txt:108–155`).

With no grants, renaming the branch, switching to read-only and mentioning files under two directories with `AGENTS.md` produced the four corrections above. A subsequent `$alpha $beta` produced two generic lines of 0.2 KB each. All six messages matched the new provider inputs in order. Both sequences were contiguous and kept their distinct IDs on replay. Only the four corrections had the preparation marker (`probe204_test.go.txt:156–228`).

Run from the checkout containing this note with cached Go modules, an available native sandbox and loopback access. The positive case places disposable worktrees outside the implicit writable roots. The control leaves `STUDY_ROOTS` empty.

```sh
job=$(rtk proxy mktemp -d /private/tmp/uah-204.XXXXXX)
roots=$(rtk proxy mktemp -d "$PWD/../uah-worktrees/roots-204.XXXXXX")
mods=$(rtk proxy go env GOMODCACHE)
rtk proxy mkdir -p "$job/src" "$job/user" "$job/tmp" "$job/home-204" "$job/codex"
rtk proxy git archive 1eaf7d44 | rtk proxy tar -x -C "$job/src"
rtk proxy cp docs/ledger/204-group-notices/probe204_test.go.txt \
  "$job/src/internal/engine/embedded/probe204_test.go"
rtk proxy cp docs/ledger/204-group-notices/stream204_test.go.txt \
  "$job/src/cmd/uah/stream204_test.go"
for base in "$roots" ""; do
  rtk proxy env -i PATH="$PATH" SHELL=/bin/bash HOME="$job/user" \
    UAH_HOME="$job/home-204" CODEX_HOME="$job/codex" TMPDIR="$job/tmp" \
    GOPATH="$job/go" GOMODCACHE="$mods" GOCACHE="$job/build" GOENV=off \
    GOPROXY=off GOTELEMETRY=off GOWORK=off STUDY_ROOTS="$base" \
    GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null GIT_TERMINAL_PROMPT=0 \
    go -C "$job/src" test -count=1 -v -run '^Test204(Probe|JSON)$' ./internal/engine/embedded ./cmd/uah
done
```

Remove only the two disposable directories after verification. The two probes passed. Existing tests also passed for resume, context transitions, transcript output, group ordering, warnings, click and selection, including `TestSession_GrantsKeptAndCheckedOnResume`, `TestPreparedContextTransitions`, `TestPrintTranscript_Prepared`, `TestMixedGroupOrderBetweenUpdates`, `TestGroupShowsApprovalsWhenOpen`, `TestClickMixedGroupScrollsByRenderedHeight` and `TestGroupHeaderSelection`.

**Before shipping**, compare ordered events, JSONL, CLI transcript, provider inputs, sidecars and Bash roots before and after the same fixtures. Test singletons, mixed severity, a failed sidecar write, unrelated interleaved rows, split delivery, identical sizes, long Unicode and control characters, resize, both themes, details round trips, selection and copy, run folds, replay, paging, clear and rewind. The proposed display has not been implemented. Testing excluded personal sessions, live models, desktop interaction, Linux and the full suite.
