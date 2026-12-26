# Local rules for uah

Read this with any brief to change, build, test or measure uah. The [agent index](../../AGENTS.md) points to the shared CTX skills. The owner sets scope, review limits, merges and publication.

## Checkouts and records

- The lead edits [LEDGER.md](LEDGER.md) only in the `uah` checkout on `main`. Check `git worktree list` in each affected repository. Report implementation evidence back to the lead. Never bring a branch’s old ledger over main’s.
- The [model](../design/model.md) and linked design records hold decisions and reasons. [Bugs](BUGS.md) holds small waiting fixes. Keep existing numeric IDs and the separate `P` sequence for performance. Check Open, Later and Done before allocating either. Reserve 111 for the old parallel experiments.
- Follow the [research brief](RESEARCH.md) for investigations. Put temporary research in `docs/ledger/NNN-shortname/`. Move lasting evidence to `docs/design/` and link it from the [documentation index](../README.md). Run the [Memoria review](../documentation/memoria.md#review-loop) even for a ledger-only edit. Commit the reviewed lock and any affected index or model with the record. Stage only owned paths.
- Implement from `main` on `ledger/NNN-shortname` in `~/Projects/Code/uah-worktrees/ledger-NNN-shortname`, including `P` when applicable. For small changes use a named branch and sibling directory there. Check for existing work before creating either. A shared runtime change gets its own branch from **uah-core’s** main and a separate `core-NNN-shortname` directory under the same root.
- At most three parallel agents, with distinct worktrees and named files. The lead checks the final diffs, integration tests and shared edits. Read commands and quote paths before running them. Use `git merge-tree` to check integration. Preserve parked branches, dirty trees, existing commits and others’ work. Never use bare `git stash` or rewrite history.

## Engineering and checks

Use the [import and size rules](../documentation/architecture.md#import-directions), established Go libraries, the official MCP SDK and native sandboxes. Keep license notices with ports. Use the real path and extend the existing fakes. Follow [Make and verify a change](../agents/changes.md) for settings, performance, review and merge checks. For runtime work, verify standalone and embedded behavior against the same source. Only published uah-core pins belong on main.

Use `<verb>(<area>): <imperative>` with `feat`, `fix`, `refactor`, `chore` or `wip`. Use a lowercase message without a trailing period or trailers. Name the bug in a review fix. Keep one logical change per commit, `chore(ledger): …` for ledger updates. Keep the `1eaf` post-commit hook enabled.

Quote globs and URLs in shell commands, since zsh stops at a pattern that matches nothing. After a push to `main`, start `scripts/ci-wait <commit>` in the background and go on with other work. It reports once, when CI has passed or at the first failure. A push to another branch starts no CI.

## Build caches

Before the first build, create a private scratch directory `S` outside the workspace and `/tmp`. Set `S` to its absolute, physical path in each build shell. Reuse it across worktrees and retries for the same job so Go can reuse compiled dependencies.

```sh
export GOCACHE="${S:?set S to the job directory}/build"
export GOLANGCI_LINT_CACHE="$S/lint"
mkdir -p "$S/tmp"
export TMPDIR="$S/tmp"
```

Keep the caches through any planned publication. Rerun the [release checks](../releasing.md#3-check-the-release-candidate) when the candidate changes. Clean up after the final process exits and no follow-up is expected.

## Review rounds

Review a change in at most three rounds, unless the owner’s brief sets another number. One round is a review, by `uah review` or by an agent, and the fixes for what it found.

1. In the first round, review the whole change. Fix each P0 and P1 finding that you can reproduce, and keep the reproduction as a test.
2. In later rounds, review only the fixes, with the last reviewed commit as `--base`.
3. Stop after the first round without a reproduced P0 or P1, and after the last round in any case.
4. Report what is still open to the owner: each finding, how to reproduce it and what you suggest. Hand the lead small P2 and P3 findings for [Bugs](BUGS.md). None of them justifies another round.

## Isolation

- Set `UAH_HOME=<scratch>/home-<job>` on each uah invocation only. Prefix scratch names with the job name, synthetic data and a disposable home. Real model calls are small probes unless the brief approves more. Past benchmark or data access does not carry over.
- Keep out of the owner’s sessions, transcripts, credentials, keychain and private harness homes. An explicitly approved data sample is read-only and limited to the agreed purpose. Never drive the desktop or send OS input. Use in-process tests or a disposable terminal.
- Signal only your own processes. Clean only your own temporary files and build caches after use. Preserve shared caches, dependencies, session history and unique evidence.
