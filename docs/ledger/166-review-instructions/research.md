# 166 · Review with instructions, and a session to continue: research

Researched at 1eaf5b76 (`feat/compaction-strategy`, equal to `main` at v1.20.2) on 2026-12-03. Codex at rust-v0.173.0 (commit fcff6f63, released 2026-12-02); paths below are under `codex-rs/`. Claude Code 2.1.336.

## Summary

`uah review` takes exactly one target, and custom instructions count as a target, so a branch review cannot carry a focus; Codex refuses the same combination today, and its users ask for it (openai/codex#22145, open). For the CLI, a one-off review already keeps a session, but the findings never reach it: the hand-over message is held only in memory and is lost when `uah review` exits, nothing prints the session's ID, and `--last` cannot find the session. The fix: let the instructions go with a target as extra instructions in the reviewer's prompt (CLI and TUI). Save held messages in the sidecar so a resumed session gets the review, as Codex records it in the thread. Then print the session ID with a resume hint, and add the IDs to `--json`.

## Current state

**Where `/review` lives.** `internal/codereview` (targets, prompts, output), `internal/session/review.go` (the run and the hand-over), `internal/agents/review.go`, `reviewrun.go` and `reviewagent.go` (the reviewer subagent), `cmd/uah/review.go` (the CLI), and `internal/tui/state/review.go` and `reviewmenu.go` (the TUI). `internal/review` is the approval auto-reviewer, not this.

### One target

- `codereview.Target` (`internal/codereview/codereview.go:51-56`) has one `Kind` (`uncommitted`, `branch`, `commit`, `custom`) and an `Instructions` field that only `custom` uses. `Prompt` (`codereview.go:73-101`) returns Codex's fixed prompt for the first three kinds, and the instructions as the whole prompt for `custom`. `Hint` (`codereview.go:106-123`) is the label: "changes against 'main'", or the instructions themselves.
- `reviewTarget` (`cmd/uah/review.go:109-144`) collects one target per flag and the positional text as a fourth, and refuses two: "review one target: --uncommitted, --base, --commit, or custom review instructions" (`review.go:137-138`). `TestReviewCommandUsage` pins this ("two targets", "instructions too", `cmd/uah/review_test.go:107-125`).
- The reviewer's system prompt is Codex's rubric, verbatim (`internal/agents/review.go:28-34`). The rubric already gives the user's instructions precedence: "more specific guidelines … may be present elsewhere in a developer message, a user message … Those guidelines should be considered to override these general instructions" (`internal/codereview/prompts/rubric.md:7-8`), and "user instructions about review scope or style take precedence" (`rubric.md:48`).

### The TUI's `/review`

`cmdReview` (`internal/tui/state/review.go:73-97`) splits the arguments at the first space:

- `/review branch <rest>`: the whole rest is the branch, so `/review branch main focus on X` reviews against a branch named "main focus on X". No merge base is found, and the reviewer gets the "find the merge base" prompt for that name (`internal/gitdiff/refs.go:107-110`).
- `/review uncommitted <text>` is not `uncommitted`: it falls through to custom instructions "uncommitted <text>".
- `/review commit <rest>`: while typing, the rest is a search over the subjects and SHAs of the newest 100 commits (`reviewmenu.go:85-90`). On Enter, `commitTarget` takes it as a SHA prefix (`review.go:101-111`), so trailing text becomes part of the "SHA".
- Anything else is custom instructions, as in Codex.

Follow-ups work in the TUI: the hand-over goes out with the user's next message ("Send your next message: it takes the findings to the agent, so 'fix the P1' works", `docs/guide.md:342`).

### What a one-off `uah review` leaves (probed)

The probe ran on a scratch export of 1eaf5b76 with `fakellm`, through the real binary ([probe.diff](probe.diff), output in [probe-output.txt](probe-output.txt)):

1. **Two sessions are kept.** The parent is `sessions/<id>.uah.json` with `source: run`, 0 runs, no first prompt and no session file. The reviewer is `subagent-<uuid>` with its session file, `"review": true` and `parent: <id>`. `uah sessions --json --all` lists both.
2. **No ID is printed.** stderr shows `uah review · changes against 'main' · <model>` and the summary line (`review.go:190`, `:218`); `reviewJSON` has no session field (`review.go:286-297`). The parent's ID is known only when the caller passed `--session-id`.
3. **The findings are lost.** `uah exec -s <parent> "fix the findings"` resumes the session (exit 0), but the model's input has one user message, "fix the findings", and no `<user_action>` review. `onReviewDone` puts Codex's exit message in `s.held` (`internal/session/review.go:196-203`, `session.go:147-148`), which lives in memory only. `saveQueue` saves the queue, the steers and the messages waiting for hooks, never `held` (`internal/session/saved.go:146-164`). The TUI has the same gap when the user quits after a `/review` before sending a message (from the code; not run in a terminal). The `!` shell records (`shell.go:103-108`) and the goal notes (`goal.go:331-333`) are held the same way and are lost the same way.
4. **`--last` cannot find it.** Straight after a review, `uah exec --last "fix them"` and `uah resume --last` fail with "no session to resume in <dir>". `latestSession` uses `session.WithHistory` (`cmd/uah/resume.go:74-76`), which skips sessions with no run and no history item (`internal/session/unused.go:140-153`). `uah resume --last` and the picker also hide `source: run` sessions (`internal/session/sidecar.go:142-151`). `uah exec --last` drops subagents (`resume.go:91`), so once the parent has history it is the one picked.
5. **The parent counts as unused.** `session.Used` (`unused.go:158-169`) is false for it, so `--session-id <same id>` takes the ID again (`internal/app/sessionid.go:28-33`; from the code, not probed).
6. **The reviewer resumes as a different agent.** `uah exec -s subagent-<uuid> "why is the P1 a bug?"` works, in the read-only sandbox; its user messages are the review prompt and the question (the reviewer's answer in between was not checked). But the system prompt is uah's host prompt, not the rubric, and the offered tools include `apply_patch` (`[Bash ViewImage SkillUse wait_shell kill_shell apply_patch]`). The main agent's `resume_agent` refuses the same session once its review has ended (`docs/design/review.md:65`). Not verified: what `apply_patch` does in that read-only session.
7. **`uah review -s <id>` is refused:** "uah review starts its own session; it cannot resume one" (`review.go:67-69`).

### Codex (rust-v0.173.0)

- **Target plus instructions: refused.** `ReviewArgs` gives `--uncommitted`, `--base` and `--commit` each `conflicts_with_all = [..., "prompt"]` (`exec/src/cli.rs:320-351`), and `build_review_request` maps exactly one of them, or the prompt, to a `ReviewTarget` (`exec/src/lib.rs:2700-2728`). The app-server's `ReviewTarget` has the same four variants (`app-server-protocol/src/protocol/v2/review.rs:40-62`). The TUI's popup has four presets, and "Custom review instructions" opens its own text box (`tui/src/chatwidget/review_popups.rs:15-66`, `:140-155`). openai/codex#22145, "Allow native review targets to accept supplemental custom instructions" (open since 2026-05-11, labels `enhancement`, `code-review`, `exec`), asks for `--base main "…"` or `--instructions[-file]`, keeping the native target. Commenters report the help text advertises `[PROMPT]` beside the targets, and that the bug still reproduces on 0.164.0.
- **Continuing: through the parent thread.** `codex exec review` sends `review/start` on the primary thread with `delivery: None` (`exec/src/lib.rs:1420-1431`). At this version `ReviewDelivery` has only `Inline` (`review.rs:10-25`); the detached delivery that `docs/design/review.md:89` mentions is gone. When the review ends, `exit_review_mode` records the `<user_action>` user message and the rendered review as an assistant message in the parent thread. It then calls `ensure_rollout_materialized`, because "review turns can run before any regular user turn" (`core/src/tasks/review.rs:211-284`). `review_history_surfaces_in_parent_session` pins that the next turn carries both (`core/tests/suite/review.rs:1313-1404`). `codex exec` prints the thread's "session id" in its human-readable header on stderr before the operation, review included (`exec/src/lib.rs:1294-1306`, `exec/src/event_processor_with_human_output.rs:494`); with `--add-dir` the header waits for a turn's start (`lib.rs:1297`, `:1400-1412`), so a review then prints none. `codex exec resume <id> [PROMPT]` or `--last` continues a thread (`exec/src/cli.rs:196-204`, `:228-258`). Not run: an actual `codex exec resume` after `codex exec review`.
- **Asking the reviewer: no.** The review runs as a child task with its own turn context (`core/src/session/review.rs:5-12`, `:135-148`). At v0.160.0 that thread was shut down when the review ended (`docs/design/review.md:70`); not checked again at v0.173.0.

### Claude Code (2.1.336)

Claude Code is closed source. These facts come from `claude --help` (2.1.336) and from its docs at code.claude.com, as a helper agent read them (`docs/en/code-review-local.md`, `ultrareview.md`, `headless.md`, `cli-reference.md`, `sessions.md`); the docs were not read again for this report. Unconfirmed items are marked.

- **`/code-review` (alias `/review`) is a bundled skill.** Without a target it reviews the current branch plus the uncommitted changes. It also takes a commit range, a branch, a PR number or a path, and an effort level. `--fix` applies the findings to the working tree, and `--comment` posts them on a PR.
- **A free-form focus with a target: not confirmed.** Without `ultra`, the text after the flags is the target; with `ultra`, plain words are a note to the review. So Claude Code has the same gap as Codex for the ordinary levels, as far as the docs say.
- **The findings land in the conversation.** In the terminal `/code-review` runs as a background forked subagent, and its findings come back to the conversation, so "fix finding 2" works as the next message.
- **`/security-review`:** its syntax and flags are not confirmed.
- **Headless continuation is generic, not review-specific.** `claude -p "/code-review …"` works. `claude -c -p "…"` continues the most recent conversation in the directory, and `claude -p --resume <session-id> "…"` continues one by ID. `--fork-session` with `--resume` or `--continue` gives the continuation a new session ID. `--output-format json` includes `session_id`. `--session-id <uuid>` names a new session: `claude --help` lists it, the docs the helper read do not (not confirmed there). `--no-session-persistence` (with `-p`) keeps nothing to resume.
- **What uah would match:** the review's findings end up in the conversation that continues (Codex records them in the thread; Claude Code's subagent reports into it), and the continuation is the ordinary resume command. Neither has a review-only "continue" flag. Only Claude Code's `--fix` runs the fix in the same command.

## What must be done

The proposed shape, CLI:

```sh
uah review --base main "focus on the sandbox changes; skip docs"   # target + extra instructions
uah review --uncommitted - < acceptance.md                         # the same, instructions from stdin
uah review --commit 1a2b3c4 "check it against plan-3.md"
uah review "check the error handling"                              # unchanged: instructions alone are the target
```

At the end of stderr (not with `-q`), after the summary line:

```
session 3f2a91c0-… · continue: uah exec -s 3f2a91c0 "fix the findings"
```

`--json` gains `session_id`, `reviewer_session_id`, and `instructions`. Then any of these continues with the review in the main agent's next input:

```sh
uah exec -s 3f2a91c0 "fix the P1"
uah exec --last "fix the P1"
uah resume 3f2a91c0                    # the TUI; not probed (it needs a terminal)
```

TUI, the same grammar (branch names and SHAs have no spaces, so the first word is the target):

```
/review branch main focus on the sandbox
/review commit 1a2b3c4 check it against plan-3.md
/review uncommitted only the Go files
/review check the error handling
```

### Part 1: instructions with a target (S)

1. `internal/codereview/codereview.go`: `Prompt` appends `t.Instructions`, when set, to the target's Codex prompt for `uncommitted`, `branch` and `commit`, as one block in the same user message. Proposed text: `"\n\nAdditional review instructions from the user:\n" + text`. `custom` is unchanged. `Hint` adds the instructions' first line, cut to about 60 characters: `changes against 'main': focus on the sandbox changes…`. Comments name the deviation from Codex (#22145). Tests in `codereview_test.go`.
2. `cmd/uah/review.go`: `reviewTarget` attaches the positional text (or `-`) to the one flag target. The text is a target only when no flag is given. The usage error for two flag targets becomes "review one target: --uncommitted, --base, or --commit". Update `ArgsUsage`, `Description`, and the `reviewJSON` field `instructions`. In `cmd/uah/review_test.go`, the "instructions too" case of `TestReviewCommandUsage` flips to a success test that checks the reviewer's first message has Codex's branch prompt and then the instructions.
3. `internal/tui/state/review.go`: `cmdReview` takes the first word after `branch`, `commit` or `uncommitted` as the target and the rest as instructions. `commitTarget` gets the first word only. `reviewmenu.go`: the `<instructions>` entry's help and the presets' help say text can follow a target. The menu keeps searching subjects until a commit is picked. `internal/tui/state/review_test.go`: new cases in `TestReview_Targets`, including `/review uncommitted only the Go files`.
4. Docs: `docs/guide.md` (the `/review` steps and the `uah review` block at `:350-357`), `docs/design/review.md` ("The menu", "Headless", and a Decision for the deviation from Codex), and `internal/tui/README.md:233` if it names the grammar. The usage section of the root README (memoria section `usage`) lists `cmd/uah/review.go`, so memoria will flag it for review. No new settings, so rule 8 of AGENT-RULES.md does not apply.

### Part 2: hand the review to a session that continues (S to M)

5. `internal/session/sidecar.go` and `saved.go`: a `Held []string` sidecar field, written whenever `s.held` changes, the way `saveQueue` writes `Queued`, and restored by `Open` into `s.held` next to `restoreQueue` (`session.go:251`). Restored messages wait for the next message, as held messages do now. They neither start a run nor go into the queue. This covers the review hand-over, the `!` shell records, and goal notes (decision D3).
6. `internal/session/unused.go`: a sidecar with `Held` counts as history in `Used` and `WithHistory`. Then `--last` finds the parent, and `--session-id` cannot take its ID again.
7. `cmd/uah/review.go`: after the summary, print `session <id> · continue: uah exec -s <short> "fix the findings"` on stderr, unless `-q` or `--ephemeral` is set (with `--ephemeral` there is nothing to continue). `reviewJSON` gains `session_id` and `reviewer_session_id`: the reviewer ID comes from the session, which knows it at `onReview` (`session/review.go:186`), so `ReviewStarted` or `ReviewFinished` needs to carry it. Update `tools/agentbench/bench/review_test.go` if its fixture pins the JSON's fields.
8. Optional, decision D4: drop the refusal at `review.go:67-69` so that `uah review -s <id> --base main` reviews inside an existing session, the one that wrote the code. Its main agent then gets the findings with its own context. `execInputs` and `app.Setup` already resume, but nothing stops two processes from having the same session open: the session lock is taken per run (`harness.ErrSessionBusy`, as `internal/session/remove.go:71-75` describes), and a review runs no run in the parent. So the review must hold the session's lock for its whole time, or refuse when another process holds it; otherwise a TUI with the session open and the review both write its sidecar. Also check that a resumed session keeps its own `source` although `review.go:79` sets `SourceRun` (not verified).
9. Tests: `internal/session`: a review, Close, reopen, and the next run's input starts with the exit message. A `!` command's record survives the same way. `cmd/uah`: `uah review --base main`, then `uah exec --last "fix"` (exit 0, the request has "User initiated a review task"). The stderr hint and the `--json` IDs. With D4, `uah review -s <id>` puts the findings in that session.
10. Docs: `docs/guide.md` (headless section and `/review` step 4: "the findings wait in the session; `uah exec -s <id>` or `--last` sends them"), `docs/design/review.md` ("Into the conversation": held messages survive a close, as Codex materializes its rollout).

Not proposed: a `--fix` or `--then <prompt>` flag on `uah review` (`uah review … && uah exec --last "fix the findings"` does the same once step 6 lands), and a way to ask the reviewer itself (D5).

## Decisions for the owner

- **D1. Instructions with a target: the positional text (recommended), or a flag.** `uah review --base main "…"` is what Codex's help already shows and what #22145 asks for first. A `--instructions` or `--focus` flag would leave the text-alone form as a second way to say the same thing. One source of text, `-` for stdin, also covers a plan file.
- **D2. Where the instructions go: the reviewer's user message, after Codex's target prompt (recommended), or the system prompt.** The rubric stays verbatim and already gives user-message instructions precedence (`rubric.md:7-8`, `:48`), and Codex's own custom target puts its text in the user message. A focus and extra rules are the same mechanism; one flag covers both.
- **D3. Save every held message (recommended), or only the review's hand-over.** The `!` shell records and goal notes are lost on a close in the same way, and the fix is one field. Restored `!` records get new IDs, so the TUI's echo match (`shell.go:103-108`) needs a check.
- **D4. Allow `uah review -s <id>` (recommended, with the lock of step 8).** Codex's TUI reviews inside the current thread, and `codex exec review` cannot resume one. With D4, a script loop is `uah exec --session-id X "implement"`, `uah review -s X --base main`, `uah exec -s X "fix the findings"`, and the agent that wrote the code gets the findings.
- **D5. Asking the reviewer follow-ups: not now (recommended).** Neither Codex nor uah's design supports it: the review ends at the first answer, `resume_agent` refuses an ended reviewer, and item 139's incident came from resuming a reviewer. The parent gets the whole review (findings, places and explanations), which answers "why is P1 a bug?" well enough. `uah exec -s subagent-…` resumes the reviewer today with uah's host prompt and `apply_patch` offered (Current state, 6). Recommended: put that on the Bugs list, to either refuse a review sidecar or keep the rubric and the review tools when it is resumed.
- **D6. Deviate from Codex (recommended).** Codex refuses a target with instructions at v0.173.0; uah would accept it. Nothing breaks for scripts that pass one target. The agent benchmark's `-review` mode compares the two without instructions.
- **D7. `/review uncommitted <text>` changes meaning (recommended).** Today it is custom instructions that start with "uncommitted"; with Part 1 it reviews the uncommitted changes with `<text>` as instructions, which is almost always what was meant.
- **D8. The appended text and the hint.** The default taken: "Additional review instructions from the user:" and `<target hint>: <first line, cut>`. The owner may prefer other words.

## Verification

- Unit: `codereview` Prompt and Hint for each kind with and without instructions. `cmd/uah` `reviewTarget` accepts each flag with text and with `-`, and still refuses two flags, `--title` alone, and empty stdin. TUI `TestReview_Targets` with the new forms, and the menu tests unchanged.
- Session: a held message survives Close and reopen and goes out with the next run, not on its own. `Used` and `WithHistory` see a held-only sidecar.
- CLI end to end (`fakellm`, as in [probe.diff](probe.diff)): `uah review --base main "focus"` routes on Codex's branch prompt, and the request ends with the instructions. Then `uah exec --last "fix"` exits 0 and its request carries "User initiated a review task". The stderr hint names the parent, and `--json` has both IDs.
- Manual: in the TUI, `/review branch main focus on X` shows `changes against 'main': focus on X`. `/review`, quit, `uah resume <id>`, send a message, and the agent has the findings. One real small review with instructions on gpt-6-astra (a probe, AGENT-RULES rule 6) to see that the reviewer follows the focus.
- Rule 4's checks, `memoria check`, and `uah review --base main` until clean.

## Size and risk

**M overall:** Part 1 is S (about 80 lines with tests, in 3 code files and docs), Part 2 is S to M (sidecar field, save and restore, `Used`/`WithHistory`, the CLI hint and JSON, tests); D4 is S on its own: the lock for the review's whole time, and two tests.

Risks: restoring held messages could send a stale message after a long gap; it is the same as a queued message, and it goes only with the user's next message. The TUI must show restored held messages, at least the review note it shows today. A sidecar `Held` written by a new uah is ignored by an old one, which loses only what it loses today. Accepting text after `branch`, `commit` or `uncommitted` changes the TUI's meaning of a few inputs (D7).

## Sources

- uah at 1eaf5b76: `cmd/uah/review.go`, `cmd/uah/review_test.go`, `cmd/uah/resume.go`, `cmd/uah/exec.go`, `internal/codereview/codereview.go`, `internal/codereview/output.go`, `internal/codereview/prompts/rubric.md`, `internal/session/review.go`, `session.go`, `saved.go`, `sidecar.go`, `unused.go`, `goal.go`, `shell.go`, `internal/app/sessionid.go`, `internal/agents/review.go`, `internal/tui/state/review.go`, `reviewmenu.go`, `review_test.go`, `internal/gitdiff/refs.go`, `docs/design/review.md`, `docs/guide.md`.
- Probe: `git archive 1eaf5b76` into the scratchpad, [probe.diff](probe.diff) added as `cmd/uah/r166_probe_test.go`, `go test ./cmd/uah -run TestR166 -v` with a job-local `GOCACHE` (fakellm only, no real model calls); output in [probe-output.txt](probe-output.txt), temporary paths shortened.
- Codex rust-v0.173.0 (fcff6f6317b5), fetched with `gh api repos/openai/codex/contents/<path>?ref=rust-v0.173.0`: `exec/src/cli.rs`, `exec/src/lib.rs`, `exec/src/event_processor_with_human_output.rs`, `app-server-protocol/src/protocol/v2/review.rs`, `core/src/session/review.rs`, `core/src/tasks/review.rs`, `core/tests/suite/review.rs`, `tui/src/chatwidget/review_popups.rs`. Issue openai/codex#22145 (`gh issue view`).
- Claude Code: `claude --help` (2.1.336); code.claude.com `docs/en/code-review-local.md`, `ultrareview.md`, `headless.md`, `cli-reference.md`, `sessions.md`, as read by a helper agent and forwarded by the lead.
