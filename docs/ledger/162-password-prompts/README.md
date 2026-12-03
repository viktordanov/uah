# 162 · Prompts from below the root agent

The folder of ledger item 162 ([LEDGER.md](../LEDGER.md#162--prompts-from-below-the-root-agent)).

- [Password prompts in the agent's commands](../../design/shell-prompts.md): the research (2026-12-01): the askpass hooks of `sudo`, ssh and git, what Codex and Claude Code do, a design over the tool bridge, the safety conditions, and four questions to measure before building. Version 2 (2026-12-03): no terminal for commands, then a password prompt only for one plain `sudo` call that uah starts itself; ssh and git left out.
- [Measurements](measurements.md) (2026-12-03): what a command that opens `/dev/tty` does today, who runs each askpass helper and what the bridge can see of it, two attacks on version 1's check, an unlocked key sent to a socket the command chose, sudo in the sandbox, and the TUI's approval path.
- [A subagent's questions, and PR #12](subagent-questions.md): the research (2026-12-03): how a subagent's approval reaches the user today and where its `request_user_input` is refused, a design that asks its questions through the parent as its approvals are, and what to take from PR #12 (a hook switches the TUI to a child's view).

Measurements and briefs for the item go here.
