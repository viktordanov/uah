# Researching a ledger item

A research pass turns an item into a plan someone else can carry out without redoing the research: what is there now, what must change, what to decide, how to check it. One agent per item; several run at the same time.

## The rules for a research agent

- Read the item's section in `LEDGER.md` first, and the Direction above it. The intent is the brief: research how to reach it. If the intent looks wrong or cannot hold, say so under Decisions for the owner; do not research a different goal.
- Work on that item only. Create its folder `NNN-shortname/` and write `research.md` there, plus other files if needed (logs, a draft patch as `*.diff`). List each file in the folder's `README.md` with one line (create it if the item has no folder yet: a title `# NNN · Title` and the list). Change nothing else: no code, no other item, not `LEDGER.md`. The one who started the pass updates the item's status and progress, and may later move the findings into a design record under `docs/design/`.
- Do not commit, push, or move branches in the main checkout.
- To build or run code, export the commit into a new directory under your scratchpad (`git archive <commit> | tar -x -C <dir>`), with its own `GOCACHE`; delete it afterwards. Never use the main checkout's binaries.
- Run uah with an isolated home (`UAH_HOME=<scratchpad>/home-<job>`), and follow `AGENT-RULES.md`. Real model calls are small probes only, unless the item says the owner approved more.
- Never stop, restart or signal a process you did not start. Reading (`ps`, `lsof`) is fine.
- Cite code as `path:line` at the commit you researched. Say what you checked and what you assumed; mark each claim you did not verify. When uah follows Codex or Claude Code, cite their source or version as the design records do (`rust-v0.172.0`, `codex-rs/...`).
- When the item asks for a decision, give a recommendation, not a survey.

## Fixing in a worktree (only when the brief allows it)

If the brief allows fixes and the fix is small and clear:

1. Create the item's branch and worktree from the branch the ledger lives on (the brief names it): `git worktree add -b ledger/NNN-shortname ~/Projects/Code/uah-worktrees/ledger-NNN-shortname <ledger branch>`.
2. Commit in small steps, in uah's format (`AGENT-RULES.md`, rule 10); the post-commit hook prefixes hashes with `1eaf`, do not bypass it. No AI attribution in commit messages.
3. Run the checks of `AGENT-RULES.md` rule 4, with a job-local `GOCACHE`, then `uah review --base <ledger branch>` until a round is clean.
4. Do not merge or push: the lead merges (`chore(ledger): merge NNN shortname`) and removes the worktree and the branch. Record the branch, the commits, the checks and the review rounds in `research.md` under "What must be done".
5. Afterwards delete the job's own caches (its `GOCACHE`), not the worktree.

Anything bigger stays a plan in `research.md`.

## The format of `research.md`

```markdown
# NNN · <item title>: research

Researched at <commit> on <date>.

## Summary
Two or three sentences: the cause or the current state, and the fix.

## Current state
What the code does now, with path:line references.

## What must be done
1. Numbered steps, each naming the files it changes.

## Decisions for the owner
Each open choice, with the recommendation first.

## Verification
The tests to add or run, and the manual checks.

## Size and risk
S / M / L, and what could break.

## Sources
Files, commits, docs, commands run.
```
