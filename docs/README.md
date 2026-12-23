<!-- memoria:section id="overview" files="guide.md configuration.md context-preparation.md design/model.md documentation/architecture.md documentation/memoria.md releasing.md releasing-packages.md releases.md" -->
# Documentation

<!-- memoria:export id="summary" -->
The task guides cover using and configuring uah. The project model connects design decisions to package contracts, tests and measured results. The ledger on main records open work.
<!-- /memoria:export -->

1. [Working records](#working-records)
2. [Design records](#design-records)
3. [Performance studies](#performance-studies)

| I want to… | Start here |
| --- | --- |
| Use or configure uah | [Task guide](guide.md), [configuration](configuration.md), [context preparation](context-preparation.md) |
| Understand a decision | [Project model](design/model.md) and [design records](#design-records) |
| Resume an effort or find an owner decision | [Ledger on main](ledger/LEDGER.md#open) and [waiting fixes](ledger/BUGS.md) |
| Change a package | [Trace a turn](architecture/README.md), [package map](../README.md#code-map) and [import rules](documentation/architecture.md#import-directions) |
| Check a performance claim | [Evidence and baselines](design/performance.md), [studies](#performance-studies) and [tools](../tools/README.md) |
| Release or check a past build | [Release guide](releasing.md), [Homebrew and AUR](releasing-packages.md) and [release evidence](releases.md) |

Use the [agent index](../AGENTS.md) for shared CTX skills and [local rules](ledger/AGENT-RULES.md) for uah. [Verification](agents/changes.md) covers tests and review. For documentation changes, follow [Memoria](documentation/memoria.md), [writing guidance](documentation/writing.md) and [section IDs](documentation/sections.md).
<!-- /memoria:section -->

<!-- memoria:section id="development" files="ledger/AGENT-RULES.md ledger/LEDGER.md ledger/BUGS.md ledger/RESEARCH.md" -->
## Working records

The [ledger](ledger/LEDGER.md) keeps each open effort’s intent, observable conditions, evidence and next actor. [Small fixes](ledger/BUGS.md) and [research briefs](ledger/RESEARCH.md) have separate homes. A result that changes the design belongs with the decision it supports, even after the effort closes.
<!-- /memoria:section -->

<!-- memoria:section id="design" files="design/state.md design/compaction.md design/compaction-strategies.md design/rewind.md design/subagents.md design/subagent-questions.md design/questions.md design/goal.md design/persistent-mode.md design/hosting.md design/model-profile.md design/gpt-6-3.md design/codex-auth.md design/system-prompt.md design/usage.md design/token-stats.md design/mcp.md design/sandbox.md design/review.md design/web-search.md design/advisor.md design/tool-bridge.md design/background-shells.md design/shell-mode.md design/shell-prompts.md design/shell-prompts-measurements.md design/keys.md design/editor.md design/prompt-history.md design/selection.md design/images.md design/inline-images.md design/file-links.md design/streaming.md design/markdown.md design/tool-calls.md design/program-status.md design/new-settings.md design/harness.md design/tui.md design/implementation.md design/sandbox-research.md" -->
## Design records

These records preserve the research and choices behind features. Check the version and the package contract before applying an earlier proposal. The [runtime integration study](design/192-runtime-integration/README.md) covers background summaries, in-memory side questions, headless output and cross-runner recovery.

| Area | Decisions and evidence |
| --- | --- |
| Runtime | [Supervisor migration](design/196-runtime/README.md), [session storage](design/state.md), [terminal hosting](design/hosting.md) |
| Conversation | [Compaction](design/compaction.md), [strategy experiments](design/compaction-strategies.md), [quality results](design/compaction-quality/README.md), [rewind](design/rewind.md), [worktree notices and context updates](design/204-group-notices/research.md) |
| Delegation | [Subagents](design/subagents.md), [child questions](design/subagent-questions.md), [questions](design/questions.md), [goals](design/goal.md), [persistent mode](design/persistent-mode.md) |
| Model input | [Profiles](design/model-profile.md), [Astra comparison](design/gpt-6-3.md), [Codex login](design/codex-auth.md), [system prompt](design/system-prompt.md), [terminal visuals and Codex comparison](design/200-prompt/research.md) |
| Accounting | [Plan usage](design/usage.md), [token statistics](design/token-stats.md), [usage log growth](design/199-usage-logs/legacy.md), [historical cleanup](design/201-usage-prune/verification.md) |
| Tools | [MCP](design/mcp.md), [login refresh](design/198-mcp-reauth/research.md), [selective discovery](design/189-mcp-upgrade/README.md), [tool bridge](design/tool-bridge.md), [web search](design/web-search.md), [advisor](design/advisor.md) |
| Review and access | [Sandbox](design/sandbox.md), [code review](design/review.md), [password prompt study](design/shell-prompts.md) and [measurements](design/shell-prompts-measurements.md) |
| Commands and input | [Background shells](design/background-shells.md), [shell mode](design/shell-mode.md), [keys](design/keys.md), [editor](design/editor.md), [prompt history](design/prompt-history.md) |
| Files and selection | [File links](design/file-links.md), [selection](design/selection.md), [pasted images](design/images.md), [inline previews](design/inline-images.md) |
| Display | [Streaming](design/streaming.md), [Markdown](design/markdown.md), [tool calls](design/tool-calls.md), [program status](design/program-status.md), [new settings](design/new-settings.md) |

The [original harness](design/harness.md), [implementation plan](design/implementation.md), [TUI plan](design/tui.md) and [sandbox research](design/sandbox-research.md) are historical. The [architecture rules](documentation/architecture.md) describe today’s boundaries.
<!-- /memoria:section -->

<!-- memoria:section id="performance" files="design/performance.md design/agent-tuning.md design/adaptive-effort-costs.md" -->
## Performance studies

The [comparison guide](design/performance.md) distinguishes local measurements, live model results and release checks. Each study keeps its own fixtures, revisions and limits.

| Question | Studies |
| --- | --- |
| How do agent changes affect task outcomes? | [Agent tuning](design/agent-tuning.md), [adaptive effort costs](design/adaptive-effort-costs.md) |
| Where does resume spend time? | [P9 readers](design/P9-mapped-history/README.md), [P10 connections](design/P10-resume-latency/README.md), [P17 picker](design/P17-resume/README.md) |
| What does each worker retain? | [P11 worker lifetime](design/P11-many-instances/README.md), [P12 allocations](design/P12-allocations/README.md), [P13–P16 scaling](design/P16-scale/README.md) |
| Which costs remain across many sessions? | [P18 workers and replay](design/P18-workers/README.md), [P19 indexing](design/P19-storage/README.md), [P20 paired baseline and probes](design/P20-baseline/README.md) |
<!-- /memoria:section -->
