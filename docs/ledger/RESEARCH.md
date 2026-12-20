# Research brief for uah

Use `ctx cat '@me/skills/ledger#passes.md'` with the item on main and the [local rules](AGENT-RULES.md). Read the relevant [decisions](../design/model.md) before proposing a change.

Write only the assigned `docs/ledger/NNN-shortname/research.md` and supporting evidence. The lead owns the ledger, Memoria and commits on main. Run probes in an isolated copy or worktree. Fixes require an explicit brief and a separate implementation worktree.

Start with a short **Summary** and **What must be done**. Cite repository, revision and `path:line` for each finding. For upstream comparisons pin the version. Include a reproducible check, observed results, limits, risks and any owner decision with its alternatives and your recommendation. State what remains untested. For runtime costs, identify which side of the [uah-core boundary](../design/model.md#runtime-boundary) owns the measurement.
