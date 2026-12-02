---
name: ledger
description: Work with the uah ledger (docs/ledger/LEDGER.md), the record of what the owner wants and why, and its views (docs/ledger/*-VIEW.md), which group ledger items for one target. Use to add an item, list or show items, record progress or change an intent, run research passes with subagents, close finished or dropped items, keep the Bugs list, make or update a view, and answer the owner's status questions in the fixed status format. Triggers on "ledger", "add to the ledger", "track this", "what's open", "research NNN", "close NNN", "view", "where are we", "status", "what changed", "how far did we get", "what's running".
---

# The ledger

`docs/ledger/LEDGER.md` records the owner's intent for each piece of open
work: what is wanted, why, the direction chosen and what must not happen.
The intent is the point, not the todo. Research and implementation follow
it later, often by agents with no other context, so write it for them.

**Items are big ideas and bigger efforts.** Bugs and small fixes get no
item: fix them directly, or, when one has to wait, add a line to the
**Bugs** list in `BUGS-VIEW.md` and remove it when it is fixed (name the
commit in the Done table only if the fix was sizable). When the owner
reports a bug, fix it; add an item only if it turns out to be a big
effort. `BUGS-VIEW.md` stays open for good.

Files:

- `LEDGER.md`: the **Open** table (one row per open item), Direction,
  **Later** (ideas and owner decisions that are not items yet), one
  section per open item under **Items** (intent and dated progress), and
  the **Done** table.
- `NNN-shortname/`: the item's folder, which appears with its first
  result. Results, briefs, test trees and reports for the item go here
  (`research.md`, logs, draft patches), with a `README.md` that indexes
  them, one line per file. `docs/design/` keeps only designs that outlive
  the item; the folder's README links them. See **Item folders**.
- `RESEARCH.md`: the brief and output format for a research agent.
- `AGENT-RULES.md`: the rules for any agent that builds, runs or tests
  uah. Include it in every such brief.
- `<NAME>-VIEW.md`: a view, a group of ledger items for one target
  (`COMPACTION-VIEW.md`, `BUGS-VIEW.md`). See **Views**.

Numbers: plain numbers (`164`), and `P1` to `P8` for the performance lane,
which keep their `P`. Never renumber, never reuse a number.

## Keep it condensed

The ledger must stay short enough to read: `LEDGER.md` under about 400
lines. Detail goes to the item's folder or a design record, never into
the ledger.

- The Open table is the overview: `Next` is at most about 15 words and
  names who acts ("Owner: …", "Agent: …", "Research: …").
- An open item's section: Intent at most about 6 lines, Progress at most
  about 5 dated lines. Fold older progress into one line ("2026-09 to 11:
  …") and move the detail to the item's folder.
- Done rows are one line: the outcome in at most about 12 words, then the
  release and commits.
- Views stay one screen where they can: the items table first, sections
  only for what the table cannot hold.

## Rules for every operation

- **Conventional commits** for every commit you make or an agent makes:
  `<verb>(<component>): <message>`, with the verbs `feat`, `fix`,
  `refactor`, `chore` and `wip`, an imperative lowercase message, and no
  trailing period. The component is the area (`tui`, `agents`, `session`,
  `engine`, `compaction`, `review`, `docs`, `infra`, …). Ledger commits are
  `chore(ledger): …`. No AI attribution in any message. Never rewrite an
  existing commit to fix its message.
- **Where the ledger lives.** In uah the ledger travels on the feature
  branch being worked on and reaches `main` when that branch merges. Edit
  it in one checkout only; if two branches changed it, merge the tables by
  number.
- **Memoria.** `docs/README.md` covers all of `docs/`, so a ledger edit
  makes it pending. After the edit, from the repository root:
  ```sh
  memoria review docs/README.md --save <scratchpad>/memoria
  memoria ack docs/README.md --packet <saved .json> --reviewer claude \
    --result no-update --note "<what you checked>"
  memoria check
  ```
  Use `--result updated` when you changed the README itself (for example
  its index of `docs/ledger/`). The note must not start with `--`. An item
  folder's `README.md` is a Memoria document of its own: `docs/README.md`
  hands the folder to it by linking it (the "Item folders" line), so a
  change in the folder makes that README pending; review and ack it too.
  `memoria check` must pass before a commit. Never edit `memoria.lock` by
  hand. An edit to this skill's files makes the root `README.md` pending
  instead (it covers `.claude/`): review and ack `README.md` the same way,
  and commit `memoria.lock` with the skill.
- Change only `docs/ledger/` (and `memoria.lock`, and `docs/README.md` when
  its index changes), and commit only those paths:
  `git commit -m "chore(ledger): <what>" -- docs/ledger/ memoria.lock`
  (add new files first: `git add docs/ledger/`).
  Other changes in the checkout are not yours. Never use `--no-verify` or
  change `core.hooksPath`. `.claude` is ignored by git: commit a change to
  this skill with `-- .claude/skills/ledger/`, and add a new file first
  with `git add -f`.
- Never rewrite the owner's intent on your own. Facts go under Progress;
  an intent changes only when the owner says so, or with a **(from
  Claude)** mark the owner is told about.
- Dates are `YYYY-MM-DD`. Name commits by short hash.
- Keep it concise. The tables are the overview; a section elaborates only
  what the table cannot say. Status lives only in the Open table, not in
  the section.
- The Open table and the sections always agree: every open item has one
  row and one section, in number order (`P1` to `P8` first). Columns: `#`,
  `Item` (a short title), `Status`, `Next` (what happens next and who
  acts: "Owner: 3 decisions", "Agent building", "Research").
- Progress lines are short: the fact, the commit or branch, the size. Fold
  owner decisions into the intent rather than piling up "Intent changed"
  lines; one progress line may note that they were folded in.

## Add an item

1. Check it is a big idea or a bigger effort. A bug or a small fix goes to
   the Bugs list or gets fixed directly instead (see above). Read Direction
   and the open items. If the new item overlaps one, extend that item's
   intent instead, and say so.
2. Number: one more than the highest plain number anywhere in the file,
   the Done table included. A performance item takes the next `P` number.
   Shortname: 2 to 4 lowercase words joined by `-`.
3. Write the intent from what the owner said: what and why, the direction
   or approach they chose, constraints, what must not happen. Quote the
   owner where the words carry meaning. Add no goals they did not state; if
   you must fill a gap, mark the intent **(from Claude)**. If the intent is
   unclear in a way that would change the work, ask one question first.
4. Add a row to the Open table (`open`, and a Next), and a section under
   Items, both in number order:
   ```markdown
   ### NNN · Title

   **Intent.** …

   **Progress.**
   - YYYY-MM-DD · Added. <known facts: commits, files, branches>
   ```
   Add `Folder:`, `Design:` and `View:` links under the heading when the
   item has them.
5. If the owner's words change the overall direction, update Direction too.
6. Report the number, title and intent as written, so the owner can
   correct it.

An idea that comes up while working, and that the owner has not asked for,
goes under **Later** as one line, not into an item. The owner promotes a
Later line to an item.

## List or show items

Read `LEDGER.md` and answer from it; do not edit. For a list, show the
Open table. Then the items marked **(from Claude)** that still need the
owner's confirmation. For one item, its intent, progress and, if it has a
folder or a design record, its summary and what must be done. Say when an
item's facts look stale (a branch since merged, a commit since
superseded).

## Answer a status question

"Where are we", "status", "what changed", "how far did we get" and "what's
running" get one fixed shape. The owner reads it at a glance, so it must
look the same every time: what moves, how far, on which branch.

Check the live state first, not only the files: agents (`ListAgents`),
branch heads (`git log -1 <branch>`), uncommitted changes in their
worktrees. A view or a progress line can be hours old.

When little time has passed and nothing changed since the last full
answer, say so in one line ("Nothing new since 14:20: the agent is still
on the review round") and stop. Give the full shape when it is the first
status answer of a session, a mark or a percentage changed, or about an
hour or more has passed.

The full shape:

1. One line: the outcome that matters most ("One job is running: …").
2. **Running now**: a table of the work an agent is doing now.
3. **Waiting on you**: built or researched work that waits for the owner.
   Leave the table out when it is empty.
4. At most two short points the owner must know (a stopped agent, an
   element the owner did not ask for, a defect).
5. One `Next:` line.

Both tables have three columns:

```markdown
| What | Progress | Branch |
|---|---|---|
| 164 · Compaction quality (overall) | `[████░░░░░░] 40%` | `feat/compaction-strategy` |
| ↳ The pilot, about 60 real calls | `[██░░░░░░░░] 20%` | `feat/compaction-strategy` |
| B1 · Elision deletes whole items | `[░░░░░░░░░░] 0%` | — |
```

- **What:** the item number (or a Bugs-list name such as `B1`) and a short
  title. Sub-steps follow their item, with `↳`. Keep a table to about
  eight rows.
- **Progress:** ten cells, one `█` for each 10 percent, `░` for the rest,
  in backticks so the bar keeps its width. The percentage is your estimate
  from the steps done and left (the ledger's progress, the agent's last
  report), rounded to 10. Show 100% only when the step is done and you
  verified it. Being on main is its own row, not part of 100%. Say once,
  under the tables, that the percentages are estimates.
- **Branch:** the branch the work is on: the item's
  `ledger/NNN-shortname` (see **Worktrees**), and the one that holds it
  when branches are stacked. The ledger's own branch once it is merged,
  `main` once that reaches main.

When the owner names a view ("status of compaction"), the tables hold only
that view's items. Otherwise group the rows by view when more than one
view has work moving, and put rows of items in no view last.

## Views

A view groups ledger items for one target, so the owner and you can aim
at a set of items together: a push, or an area (`COMPACTION-VIEW.md`). A
view is a lens on the ledger, never a second ledger: intent and progress
stay in `LEDGER.md`, and a view only says where each of its items stands,
what waits for the owner and what to read. `BUGS-VIEW.md` is the one
exception: it also holds the Bugs list itself.

- **Make one** when the owner names a group of items or a target. File:
  `docs/ledger/<NAME>-VIEW.md`, `<NAME>` in capitals with `-`. Follow
  `views.md` next to this skill for the shape.
- **An item can be in several views.** A view may also list small items
  from the Bugs list that belong to its target, by the name the Bugs list
  gives them.
- **Keep views current.** Every ledger commit that changes an item also
  updates each view that lists it, in the same commit, with the view's
  "last updated" date. When you answer a status question from a view,
  update it first if it is stale.
- **Target a view.** When the owner names a view ("work on the compaction
  view", "status of compaction"), take its items as the scope: its order,
  its `[next]` items, its waits.
- **Delete a view** only when the owner says its target is finished. The
  deleting commit names it, so it can be recovered from history.
  `BUGS-VIEW.md` is never deleted.

## Item folders

Every open item with results has `docs/ledger/NNN-shortname/`. When you
create one:

1. Write its `README.md`: a title (`# NNN · Title`), links back to the
   item's section and its views, then one line per file in the folder and
   per design record it relies on.
2. Link it from the item's section (`Folder:`) and from the "Item folders"
   line of `docs/README.md`'s Work list.
3. Review and ack the new README and `docs/README.md` (see the Memoria
   rule).

## Worktrees

An item that gets built, or researched with fixes, works on its own
branch and worktree:

1. Create them from the branch the ledger lives on:
   `git worktree add -b ledger/NNN-shortname ~/Projects/Code/uah-worktrees/ledger-NNN-shortname <ledger branch>`.
2. Record the branch in the item's Progress and in every view that lists
   the item, and name it in status answers.
3. When the work is verified (`AGENT-RULES.md`, rule 17), merge it into
   the ledger's branch with `git merge --no-ff ledger/NNN-shortname -m
   "chore(ledger): merge NNN shortname"`.
4. Then remove the worktree and the branch:
   `git worktree remove ~/Projects/Code/uah-worktrees/ledger-NNN-shortname`
   and `git branch -d ledger/NNN-shortname`. Record the merge commit in
   Progress.

## Record progress or change an item

- Progress: append a short dated line under **Progress.** Update the
  item's Open row (Status and Next) in the same edit. Statuses: `open` ·
  `researching` · `researched` · `in progress` · `ready for review` ·
  `done` · `dropped`. `ready for review` is prepared work (research,
  mockups, a verified branch) waiting for the owner's opinion; its Next
  says what the owner looks at.
- Intent: rewrite it with the owner's new words and decisions, and drop
  the **(from Claude)** mark once they confirm it. If the change is not
  obvious from the intent, add one progress line saying what changed.
- Merging one item into another: move what matters of its intent into the
  other item's intent ("Absorbed NNN: …"), then close it as merged.
- When you implement an item, add progress lines as you go (commits, what
  is left); do not wait for the end.
- Decisions that need the owner are written as "Open, default taken" in
  the item's design record or progress, not asked mid-loop
  (`AGENT-RULES.md`).

## Research items

The owner names the items ("research 128, 162"). For each:

1. Set its Open row to `researching` (Next: "Research, <runner>"), and
   commit.
2. Start one agent per item, in the background and in parallel. Give
   each the item number and this brief: "Research ledger item NNN. Read
   `docs/ledger/RESEARCH.md` and follow it exactly. The item's section in
   `docs/ledger/LEDGER.md` is your brief. Repository: <path of the
   checkout>. Write only `docs/ledger/NNN-shortname/`." When the agent
   will build, run or test anything, add "Follow
   `docs/ledger/AGENT-RULES.md`." Add "Fixes are allowed (RESEARCH.md,
   Fixing in a worktree)" only when the owner says so. The agent is a
   Claude subagent unless the owner names another runner; for `uah exec`,
   run each in the background as
   `uah exec -m <model> -e <effort> -C <checkout> -q -o <scratchpad>/NNN.txt "<brief>"`.
   For a Claude subagent, pass `effort: "higher"` for items that touch
   concurrency, protocols or persistence.
3. As each agent finishes, read its `research.md`. Check that it follows
   the format, cites `path:line`, and researched the stated intent, not
   another goal. Send it back with the gaps if not.
4. Set the Open row to `researched` with a Next (usually "Owner: N
   decisions"), add one progress line with the size, the runner and the
   plan in brief, link a new folder as **Item folders** says, and commit
   the folder and the ledger together.
5. Report per item: the summary, the size, and the decisions it puts to
   the owner.

Agents never edit `LEDGER.md`; only you do, so parallel agents do not
conflict.

## Close an item

When an item is done (the owner confirms, or its work is merged) or
dropped (the owner says so):

1. Remove its Open row and its section.
2. Add a row at the top of the Done table:
   `| YYYY-MM-DD | NNN | Title | <outcome in a few words, commits> |`;
   for a dropped item, `Dropped: <reason>`; for a merged one,
   `Merged into NNN`. Name the release when there is one (`v1.18.0`).
3. Delete its folder `NNN-shortname/` if it exists, and its link from
   `docs/README.md`. Move any design that outlives the item to
   `docs/design/` first. The closing commit keeps the folder in history:
   in its message body, name the folder and say it can be recovered with
   `git show <commit>^:docs/ledger/NNN-shortname/`.
4. Update every view that lists it, then Memoria, then commit:
   `chore(ledger): close NNN <shortname>`.

Also offer to close items whose progress shows the work is finished.
