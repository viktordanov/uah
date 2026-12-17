# Rules for agents that build, run or test uah

Give these rules to every agent that changes uah, runs it, or runs its tests, benchmarks or probes, together with its brief. Rules 1 to 10 are uah's own (the old ledger's "Rules" and "Parallel work"). Rules 11 to 17 come from incidents in the owner's other repository, web-tty, on 2026-11-05, when six agents ran in parallel while the owner was away; they apply to any repository.

## How uah is built

1. **Lean on libraries and existing tech:** uah-core, uagent, the OS sandboxes, official SDKs (MCP), Go libraries (Starlark, SQLite). No hand-rolled protocols or parsers when a library exists. Ported code keeps its license notice.
2. **Files: one concern each,** no grab-bags, no confetti. Roughly ≤ 400 lines per file and ≤ 15 cyclomatic complexity per function outside the TUI's big switches. Do not overcorrect.
3. **Tests go through real paths:** the fake runner, the real runner, `fakellm`, real sandbox runs. Extend fakes rather than add mocks.
4. **Every merge to `main`:** `go test -race ./...`, `golangci-lint run ./...` and `GOOS=linux golangci-lint run ./...` at 0 issues, `memoria check` OK, conventional commits without trailers. Push, then CI must be green.
5. **The runtime changes by release.** Tag uah-core changes and move uah to the published tag. Since v0.14.0 both `uagent` and `uah-core-runner` ship from uah-core. The [archived uagent module](https://github.com/viktordanov/uagent) ends at v0.10.1. See the [release guide](../releasing.md#1-release-changed-libraries).
6. **Real model calls: small probes only.** **(from Claude)** The owner has approved larger runs for single items: P7's agent benchmark ("Full harness and loop") and 164's experiments on the owner's sessions.
7. **Decisions that need the owner** are written into the item's design record as "Open", with the default taken, not asked mid-loop.
8. **A feature that adds settings** ships with its keys in `docs/configuration.md`, its task guide in `docs/guide.md`, its line in the root README's features and settings table, and a section in the built-in `uah-customization` skill, with any example copied as written (a test keeps it equal to the reference), and an entry in `config.NewSettings`, which the update notice and `uah config update` use (`TestNewSettingsCoverNewKeys` fails without it). uah never adds a setting to the user's config file, and the skill is what an updated uah gives every user, so asking the agent "how do I turn on X" works after an update (item 160).
9. **Parallel work:** at most 3 subagents at once, each in its own worktree (`git worktree add ~/Projects/Code/uah-worktrees/<lane> -b <lane> main`), each owning a named set of files. A ledger item's work uses `ledger/NNN-shortname` in `~/Projects/Code/uah-worktrees/ledger-NNN-shortname` instead, created from the branch the ledger lives on (the `ledger` skill, Worktrees). The main session reviews each diff, reruns the tests, merges, resolves conflicts in shared files (`internal/config/config.go`, `README.md`, `internal/engine/embedded/tools.go`), and does the Memoria review.
10. **Commits** are `<verb>(<component>): <message>`: the verbs `feat`, `fix`, `refactor`, `chore` and `wip`; the component is the area (`tui`, `agents`, `session`, `engine`, `compaction`, `review`, `docs`, `infra`, `ledger`, …); the message is imperative and lowercase, with no trailing period. A review fix names the bug it fixes, never "review fix:". One logical change per commit. No AI attribution. The post-commit hook gives hashes the `1eaf` prefix: never bypass it (`--no-verify`, `core.hooksPath`).

## The owner's machine and data (from web-tty)

11. **No OS-level input.** Do not use CGEvent, System Events, osascript, `cliclick` or anything else that posts keys, clicks or cursor moves, and do not change focus. Drive uah in-process: `fakellm`, the TUI tests, `tools/perf`, `uah exec`. (Incident: synthetic keys reached the owner's terminal.)
12. **Isolate the home.** Run uah for a test or a benchmark with `UAH_HOME=<scratchpad>/home-<job>`, set on the command, never exported, and never for git or go. Use the owner's `~/.uah` only when the item says so, and then read-only (164 reads copies in `~/.uah/cache/compaction-lab`). (Incident: a run loaded the owner's saved remotes and connected to them.)
13. **Credentials are off limits.** Never read, copy or modify `~/.claude`, `~/.codex`, the credentials under `~/.uah`, or the keychain, other sessions' transcripts included. uah reads its own login when it runs; you do not. (Incident: an agent read `~/.claude` transcripts.)
14. **Own processes only.** Kill only PIDs you started. Never stop the owner's uah sessions.

## Shared files and commands (from web-tty)

15. **Prefix scratch files with the job name** (`review-<job>-N.txt`). (Incident: two jobs wrote the same `review-4.txt`.)
16. **Read a command before you run it.** Quote paths and variables with care. Use `git merge-tree` for merge checks, and never use bare `git stash`. Never rewrite existing commits: no `filter-branch`, no rewording rebases, no amending a commit another builds on. (Incident: a quoting mistake ran the wrong git command.)

## Done means done (from web-tty)

17. **The definition of done comes before the report.** On the final head: it builds, rule 4's checks pass, `uah review --base main` (never `--fast`, never a lower effort, no round cap) has come back clean or each skipped finding has a written reason, and `git merge-tree` against `main` is clean. The lead checks each again before recording it. (Incident: several agents reported done before this was true.)
