# The shape of a view

Read this when you make a view or change its shape. `COMPACTION-VIEW.md`
and `BUGS-VIEW.md` in `docs/ledger/` are worked examples.

```markdown
# View of the ledger: <target>

Started YYYY-MM-DD, last updated YYYY-MM-DD. This is a view, not a second
ledger: `LEDGER.md` stays the record of intent and progress. This file
shows, for the items below, where each stands, what waits for the owner
and what to read. It is updated with every ledger commit that touches
these items.

Marks: `[done]` finished (on `main` unless the row names a branch) ·
`[run]` an agent is working now · `[wait]` waits for the owner · `[next]`
can start, not started · `[later]` depends on something unfinished.

## The items

| # | Item | Mark | Waits for |
|---|---|---|---|
| NNN | <the Open table's title> | `[wait]` | Owner: <what to decide or look at> |

## <One section per item, only for what the table cannot say>

The state in a few lines: what is built and where (branch, head), the
numbers that matter, each sub-step with its mark, what to read
(`path`, section name).

## Related, outside this view

Items in no group here that this view's items depend on, one line each.

## Order (from Claude)

The order you suggest for the view's items, with the reason. Mark it
**(from Claude)** until the owner confirms it.
```

Rules for the shape:

- **A tree first, when the view has groups.** A view may group its items
  under numbered headings (`## 1. Fix what's broken`), one per goal, each
  naming its branch. Draw the groups as an ASCII tree in a code block at
  the top, one line per item or sub-step with its mark, then one short
  table per group. `COMPACTION-VIEW.md` is the example. Groups belong to
  the view; they are not a new kind of ledger entry.
- **The items table comes first** when there are no groups. One row per
  item, in the order the owner should look at them, not by number. `Waits for` names who acts
  and on what. The Open row in `LEDGER.md` stays the place for status.
- **Bugs-list entries** can be rows too, by the name the Bugs list gives
  them (`B1`), when they belong to the view's target. Their text stays in
  `BUGS-VIEW.md`.
- **Sections are optional.** Add one only when an item has sub-steps,
  numbers or reading the table cannot hold. Keep it to facts and
  pointers; the intent stays in `LEDGER.md`.
- **Paths** are relative to the repository root unless they start with
  `~`. Name commits by short hash and branches by full name.
- Add an extra section when the target needs it, such as how a result is
  measured.
- A view that tracks a push may also hold "Running now" and "Decisions
  waiting".
