<!-- memoria:section id="overview" files="guide.md design/harness.md design/tui.md design/implementation.md design/state.md design/sandbox-research.md design/sandbox.md design/subagents.md design/compaction.md design/mcp.md design/usage.md design/images.md configuration.md ledger/LEDGER.md ledger/AGENT-RULES.md ledger/RESEARCH.md ledger/BUGS-VIEW.md ledger/COMPACTION-VIEW.md ledger/RUNTIME-VIEW.md documentation/architecture.md documentation/memoria.md releasing.md releasing-packages.md context-preparation.md design/shell-mode.md design/streaming.md design/markdown.md design/rewind.md design/selection.md design/codex-auth.md design/hosting.md design/editor.md design/system-prompt.md design/web-search.md design/review.md design/prompt-history.md design/tool-calls.md design/keys.md design/questions.md design/goal.md design/file-links.md design/background-shells.md design/tool-bridge.md design/persistent-mode.md design/gpt-6-3.md design/inline-images.md" -->
# Documentation

<!-- memoria:export id="summary" -->
The task guides for using uah, the configuration reference, the context preparation guide, design records for the harness, the TUI, state storage, sandboxing, compaction, MCP, subagents, pasted images, streaming, Markdown rendering, going back to an earlier message, selecting text with the mouse, editing the prompt in an editor, the system prompt, web search, `/diff` and `/review`, goals (`/goal`), prompt history and the composer's height, how tool calls read in the transcript, file links and the peek overlay, keeping the ChatGPT login fresh, and running uah as a terminal host backend, plus the architecture rules and documentation procedure for uah.
<!-- /memoria:export -->

Where to start:

1. The [root README](../README.md): what uah does, how to start, and a link to every package README.
2. The [architecture rules](documentation/architecture.md): the packages, what may import what, and the rules every change follows.
3. The package README of the code you change: its current contract.
4. The [configuration reference](configuration.md).

The design records below keep the research and the decisions behind each feature. Each has a `Status:` line; the ones marked historical describe a design that was replaced, and name what replaced it.

Design:

1. [Harness design](design/harness.md) (historical): what the runner provided, what the harness added, the two engines it planned, and the scope accepted then.
2. [TUI design](design/tui.md) (historical): the framework choice, architecture, screens, keys, and commands as first designed, and the move from Bubble Tea to uah's own terminal layer with its measurements, and how a window scrolled up holds its text while output arrives.
3. [Implementation spec](design/implementation.md) (historical): the first plan of packages, files, types, and milestones; the [architecture rules](documentation/architecture.md) have today's packages.
4. [State storage](design/state.md) covers the session files, [checkpoint recovery and measurements](design/state.md#checkpoint-resume) and the rebuildable SQLite index.
5. [Sandboxing and approvals: research](design/sandbox-research.md) (historical): how Codex sandboxes and approves commands, and the options for uah.
6. [Sandboxing and approvals: plan](design/sandbox.md): the decisions (Codex's defaults), how a command runs, the packages, the phases, the 1.8.4 hardening (the sandboxing scripts kept read-only, patches that never follow a symlink put in after the check, forbid rules first for every patch), and the auto-reviewer: what Codex's does, uah's review conversation with deltas and read-only commands, and its measurements.
7. [Subagents](design/subagents.md): how Codex and Claude Code run subagents, the plan for uah, and why the main agent now leaves running subagents alone (the owner's sessions measured, the causes, and an A/B run).
8. [Compaction](design/compaction.md): how Codex compacts, locally and remotely, what the runner supports, the design, the offline evaluation over recorded sessions and its numbers, the state ledger, elision, the kept calls and the summary prompt, remote compaction with its probes, and the open decisions.
9. [MCP](design/mcp.md): how Codex runs MCP servers, how their tools run as the runner's remote jobs, resources, prompts, restarts, tool list changes, and logins in a running session, OAuth, the validation findings, and the open decisions.
10. [Subscription usage](design/usage.md): how Codex reads the ChatGPT plan's rate limits, what uah can read with the same login, and the design uah built in [internal/usage](../internal/usage/README.md), which `uah usage`, `/status`, the footer, and `uah doctor` read.
11. [Pasting images](design/images.md): how Codex and Claude Code paste images, what the runner and uagent carry, and the design with its open decisions.
12. [Shell mode](design/shell-mode.md): how Codex and Claude Code run a `!` command the user types, and how uah runs it and adds it to the conversation.
13. [Streaming the answer](design/streaming.md): how Codex streams the answer, why the runner needs no change, and how the embedded engine tees each turn request's stream into the TUI.
14. [Markdown rendering](design/markdown.md): how Codex draws and streams Markdown, the parser, incremental rendering by blocks, tables that fit the width, cached highlighting, the look chosen for code, tables, quotes, and headings, and the benchmarks that gate it.
15. [Going back to an earlier message](design/rewind.md): Codex's backtrack and Claude Code's rewind, and how uah cuts the context at an earlier message while the session file keeps the old branch.
16. [Selecting and copying text](design/selection.md): what Codex and other terminal programs do with the mouse, and how uah selects transcript text, keeps it on its text while the transcript moves, scrolls a drag held at the edge, and copies it on release with a toast.
17. [Keeping the ChatGPT login fresh](design/codex-auth.md): when and how Codex refreshes its token in `auth.json`, and how uah does the same with Codex writing the same file.
18. [Integration with the terminal host](design/hosting.md): what the terminal host needs from a harness, and the changes that let it run uah inside the mechanisms it keeps for every harness.
19. [Editing the prompt in an editor](design/editor.md): what Claude Code's and Codex's ctrl+g do, and how uah runs `$VISUAL` or `$EDITOR` on a draft file the sandbox cannot reach, with the terminal released, and keeps its images.
20. [The system prompt](design/system-prompt.md): Codex's prompt for gpt-6.1-sol with the nine changes uah needs, each with its reason, and Codex's `<environment_context>` at the end of the system message.
21. [Web search](design/web-search.md): how Codex offers the hosted `web_search` tool, what the runner sends and drops, how uah offers it, shows each search, and puts the dropped searches back into later requests by insertion, the probes on openai-codex, and the limits.
22. [`/diff` and `/review`](design/review.md) covers the Git diff, the read-only reviewer, its limits, confidence and findings, instructions for each target, and how to continue a CLI review with `uah resume` or `uah exec -s`.
23. [Prompt history and a taller composer](design/prompt-history.md): how Codex stores prompts in `history.jsonl`, recalls them with ↑ and ↓, and searches them with ctrl+r, what Claude Code does, and how uah does the same with Codex's file format plus each prompt's workspace, shows each folder only its own prompts as Claude Code does, resolves the key conflicts, and grows the composer to half the window.
24. [Tool calls in the transcript](design/tool-calls.md) covers compact groups and edit summaries, the command classifier, individual tool rows, error and MCP results, and how an approval finds its call.
25. [Send keys](design/keys.md): how Codex and Claude Code bind send-now and queue, what the terminal reports about ctrl+enter and shift+enter (tmux measured), and why uah binds enter to send before the next model request and tab to queue in every terminal, as Codex does.
26. [Agent tuning](design/agent-tuning.md): every agent-benchmark measurement of uah against Codex, the experiments (freeform `apply_patch`, async prompts, wake policies and their preamble, a primed first turn, effort by turn, an automatic check after edits), the full suite against Codex, adaptive effort's rules (Lean mode while measured), escalation on failure, and the prompt cache, parallel approvals, network commands escalated up front, what adaptive effort costs in chats of several messages (the per-effort prompt cache), leaving subagents alone, what was decided, and the release-note summary.
27. [Adaptive effort costs](design/adaptive-effort-costs.md): effort updates, which keep one prompt cache across effort switches, what keeping one prompt cache per effort costs, what lower effort saves in usage and time, a three-term model that matches the benchmark within about 2 points, projections by session length, usage on a subscription, how certain each claim is, and how often real sessions' pauses outlast the cache.
28. [The agent's questions](design/questions.md): Codex's blocking `request_user_input` (its schema, where it is offered, the TUI overlay, the answer's encoding, `codex exec`'s refusal) and Claude Code's AskUserQuestion, and how uah offers Codex's tool where a user answers, waits for the answer as for an approval, and draws the picker above the composer; and how subagents may ask too, through their parents, when `[questions] subagents` is on.
29. [Goals](design/goal.md): Codex's `/goal` (how the goal is stored and shown to the model, when it continues, who decides it is done, its budget and guards, the commands and the footer, compaction, subagents) and the loops of Claude Code's ralph-loop and oh-my-opencode, and how uah keeps the goal in the session with Codex's tools and texts, plus a cap on continuations, up to 16 goal turns in one run, and a stricter no-progress guard.
30. [File links and the peek overlay](design/file-links.md): how screenshot previews work in tmux with SIXEL, what Codex links and how terminals take OSC 8, and how uah links the paths in its transcript, opens one on a click in an overlay, the editor, or the system's opener, keeps its line renderer correct with hyperlinks, and draws the agent's web links as hyperlinks to the whole URL on every line they wrap to.
31. [Background shells](design/background-shells.md): what `Bash` does with a long command today, what the owner's sessions show about long and detached commands, how Codex and Claude Code run background processes, and the plan: `background` on `Bash`, a notice on exit through `Session.Inject`, `wait_shell`, `kill_shell`, and `/ps`.
32. [Scripted tool calls](design/tool-bridge.md): how `uah tool` reaches MCP tools and Computer Use through a session socket in `$TMPDIR`, how hooks and approvals apply, and what the model learns from Bash's description and the prepared context.
33. [Program status](design/program-status.md): OSC 7501, the program status protocol: what the TUI reports for the session and each subagent (idle, working, blocked on an approval, a question, or a login, done, error), how a report goes out in the frame's write, and what was left out (progress, feature detection, tmux).
34. [Token statistics](design/token-stats.md): `uah stats`, the tokens of every session by day, week, month, model, workspace, or source, with descriptive statistics; what uah records, what TokScale does, the gaps (runs across midnight, auto-review), and the open decisions.
35. [The advisor](design/advisor.md): how Claude Code's advisor tool works (the server tool, what it forwards, the system prompt's section on when to call it), and uah's `advisor`: a stronger model on the openai-codex subscription, or any program that reads the conversation on stdin, such as `claude -p` or `uah exec -`; the limits, the trust rules, and what the real runs found
36. [New settings after an update](design/new-settings.md): how Codex and Claude Code record what they showed, the options for telling people about a new setting, and what uah does: a one-time notice in the TUI, `uah config update` adding the setting commented out, and the customization skill
37. [Password prompts in the agent's commands](design/shell-prompts.md): research on answering a command's `sudo`, ssh, or git password prompt from the TUI through the programs' askpass hooks and the tool bridge, what Codex and Claude Code do, and the safety conditions; version 2 measures it, starts commands without a terminal, and answers only a plain `sudo` call that uah starts itself; not built
38. [Compaction strategies](design/compaction-strategies.md): experiments for compaction that still works after many rounds: what the owner's sessions show, how real sessions are used with approval, the research, the chained harness and its probes, hypotheses H1 to H14 with their decision rules and results, and one `compaction.Strategy` in the architecture. Its [real-call results](design/compaction-quality/README.md) (pilot, full run, S1c, S4, E6) decided the 8,000-token ledger.
39. [One model profile](design/model-profile.md): the table in `internal/models` of how each model family counts tokens, whether earlier history may change without losing its reasoning, and whether old reasoning is replayed; what reads it, and what stays outside it (ledger item 165).
40. [Subagent questions](design/subagent-questions.md): how a subagent's `request_user_input` reaches the user through its parents, as its approvals do, behind `[questions] subagents`; Esc skips; what was taken from PR #12 (ledger item 162).
41. [Password prompts: measurements](design/shell-prompts-measurements.md): what a command that opens `/dev/tty` did under uah, how the askpass helper's parent can be found, and why ssh and git HTTPS were dropped (ledger item 162).
42. [Persistent mode](design/persistent-mode.md): Codex's effort `persistent` (the `disabled` effort on the wire, the developer messages that turn it on and off, the turn's 24-hour budget and its renewal, compaction, children), and how uah sends the same messages from the session, adapted to its tools.
43. [GPT-6.3 Astra and Codex 0.177](design/gpt-6-3.md): what uah changed for gpt-6.3-astra, what was checked against Codex 0.177, the real calls, and the default-model options.
44. [Images in the transcript](design/inline-images.md): how Codex draws images, and uah's kitty placeholder cells, thumbnails above the prompt, previews under your messages, and the Open decisions.
45. [Mapped history study](design/P9-mapped-history/README.md) compares replay and seeking on a synthetic session.
46. [Connection study](design/P10-resume-latency/README.md) traces the time to the first visible answer after a resume.
47. [Concurrent workers](design/P11-many-instances/README.md) compares memory, CPU and response times with v1.23.3 and the first v1.24 preview.
48. [Allocation pressure](design/P12-allocations/README.md) compares ordinary Go buffer reuse and experimental arenas when resuming long sessions.
49. [Worker and terminal trials](design/P16-scale/README.md) compare P12 with improved recovery scanning, input retention and rendering in up to 64 workers.
50. [Opening a session](design/P17-resume/README.md) compares the picker, direct resume, SQLite and file reads, and the cost of long histories across workers.

Reference:

1. [Using uah](guide.md): one task guide per feature, grouped by area: setup (AGENTS.md and skills, MCP servers, hooks, prompts, `/config`, the shell), models and requests (model and effort, adaptive effort, plan usage, retries), working in a session (questions, goals, subagents, images, shell mode, web search, `/diff` and `/review`, compaction, background shells, scripted tool calls, the advisor, and [computer use on macOS](guide.md#312-computer-use-on-macos)), permissions, sessions and history, and headless `uah exec` (events, exit codes, tool policy).
2. [Configuration](configuration.md): every configuration key with its type, default, flag, and merge rule; the home `~/.uah` and its files, the configuration layers, the precedence, and complete examples.
3. [Context preparation](context-preparation.md): the opening message, updates to permissions and project rules, path checks before a patch, the module format and when a module applies, placeholders, where modules come from, the library, security, the commands, recipes, and troubleshooting.

Work:

1. [Ledger](ledger/LEDGER.md): the owner's intent for each open item, its status and progress, the direction, ideas for later, and the Done table.
2. [Agent rules](ledger/AGENT-RULES.md): the rules for any agent that builds, runs, or tests uah.
3. [Research brief](ledger/RESEARCH.md): how a research agent works on a ledger item, and the format of its `research.md`.
4. [Bugs view](ledger/BUGS-VIEW.md): the Bugs list, small fixes that wait.
5. [Compaction view](ledger/COMPACTION-VIEW.md) covers the earlier fixes, verified tool outcomes (173), checkpoint resume (P3) and background compaction (186).
6. [MCP upgrade](ledger/189-mcp-upgrade/README.md) separates the wider study from the SDK, catalog and discovery changes.
7. [Runtime view](ledger/RUNTIME-VIEW.md) shows the v1.24 dependencies, parallel tracks and worktrees.
8. [Runtime integration](ledger/192-runtime-integration/README.md) includes the plan, reproducible measurements, release order and cleanup.
9. [v1.24 release notes](https://github.com/viktordanov/uah/releases/tag/v1.24.0) include the measured runtime changes and links to the samples.
10. [One reusable runtime](ledger/196-runtime/README.md) tracks the supervisor move into uah-core, provider and API updates, and MCP integration in v1.24.
11. [Concurrent turns and history costs](ledger/P18-workers/README.md) compares end-to-end worker costs, history replay and SQLite updates.
12. [Filesystem checks and session queries](ledger/P19-storage/README.md) measures warm opens and the cost of indexing long prompts.
13. [Performance baseline](ledger/P20-baseline/README.md) records the costs left after v1.24.2 and the script that compares a change with it, interleaved.

Maintenance:

1. [Architecture](documentation/architecture.md): the package roles and rules every change follows.
2. [Writing guidance](documentation/writing.md): voice, README shape, and what belongs where.
3. [Section IDs](documentation/sections.md): the IDs that map README sections to source files.
4. [Memoria procedure](documentation/memoria.md): which README covers a file, how to review and acknowledge documentation after a change, and what to do when the documentation rules change.
5. [Release uah](releasing.md) starts with the [checklist template](releasing.md#release-checklist) and covers library pins, local preflight, publication and cleanup.
6. [Homebrew and AUR](releasing-packages.md) covers archive verification, the formula, the Arch build on `minima` and the signed AUR push.
<!-- /memoria:section -->
