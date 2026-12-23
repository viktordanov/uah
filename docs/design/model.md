# What guides uah

uah is a Go coding agent for interactive terminal sessions and headless work. A person can steer a run, inspect its effects and come back to the same conversation. Many agents must be affordable to keep open together. Measure what a user waits for and what each idle instance retains.

1. [Where a change belongs](#runtime-boundary)
2. [What must survive](#conversation-and-recovery)
3. [What the evidence supports](#performance)
4. [What remains undecided](#open-choices)

The owner chose to keep core separate on 2026-12-16 and prioritized many simultaneous instances on 2026-12-17. Treat Codex parity and measured gains as working principles inferred from earlier trials. Check the original decision before assuming either is a requirement.

Use the [ledger on main](../ledger/LEDGER.md) to pick up work. This page explains the decisions behind it. The [package map](../../README.md#code-map) describes current contracts. Dated designs preserve the reasoning and the versions compared, including alternatives that never shipped.

## Runtime boundary

A product change can reach two hosts. Keep the shared behavior in a separately released Go module so the standalone runner exercises the same recovery and provider code as the embedded path.

Moving the supervisor into core in [196](196-runtime/README.md) removed a separate release and pin. The [archived uagent module](https://github.com/viktordanov/uagent) ends at v0.10.1. Use the [pin](../../go.mod) to inspect the matching core source, including when a sibling checkout has moved on.

| Change | Decision and reason | Check |
| --- | --- | --- |
| Provider or API | Shared defaults, Responses transports and generated bindings belong in [core](https://github.com/viktordanov/uah-core/blob/main/CONTRIBUTING.md#providers-and-bindings). UAH selects the login, model, tools and effort. A wire update cannot settle a model capability. | [Compare requests](../../internal/engine/embedded/clients_test.go) and [refresh model metadata](../../internal/models/README.md) separately. |
| Model differences | Use [one model profile](model-profile.md) for estimates and reasoning behavior so the context meter and compactor agree. Codex is a versioned reference. Record deviations and test the actual provider. | [Profiles](../../internal/models/profiles.go) and [tool estimates](../../internal/compaction/estimate_test.go). |
| MCP and scripted tools | [189](189-mcp-upgrade/README.md) keeps direct tools by default. Search saves schema bytes but can cost another turn. Use the same filtered catalog and approval path for direct, discovered and [scripted](tool-bridge.md) calls. [Signing in again](198-mcp-reauth/research.md) refreshes access for a fresh call. Keep the tool set stable during the run and never replay a rejected call. | [Discovery and approval](../../internal/engine/embedded/mcpsearch_test.go). Plugins and MCP background jobs were excluded. |
| Permissions | UAH owns workspace trust, rules, hooks and consent. A child or a desktop script cannot acquire permission from model text. | [Approval order](../../internal/approval/README.md), [child modes](../../internal/agents/mode_test.go) and [Computer Use](../guide.md#312-computer-use-on-macos). |

[Trace a turn](../architecture/README.md) for the call path. The [import rules](../documentation/architecture.md#import-directions) keep product policy outside the runtime. Test both hosts against the same source, then verify the public pin without local replacements.

## Conversation and recovery

The [session loop](../../internal/session/loop.go) owns the live conversation. Run execution and display can change independently because each consumes ordered events through a [defined seam](../../internal/engine/engine.go).

- **Resume.** The [journal, run records and sidecars](state.md) are authoritative. Rebuild [SQLite](../../internal/store/README.md) and picker caches from them. A checkpoint accelerates the next request, paging bounds the transcript, and neither replaces the log. Saved rewind cuts still require [full replay](../../internal/session/pages.go).
- **Transcript.** [Group notices](204-group-notices/research.md) for display only. Preserve the order of every grant decision and context correction. A rewind drops directory instructions with their prompt, including a queued batch, and retains session corrections.
- **Interrupted effects.** Record readiness before dispatch. Reconcile a late result by operation identity. When the effect is uncertain, report it and avoid repeating it. [Cross-runner recovery](../../internal/engine/embedded/recovery_parity_test.go) exercises this distinction. P20 superseded P4’s original flush choice. The [macOS barrier policy](state.md#syncing-the-session-file) accepts loss of the newest records on power failure and retains the full pre-dispatch flush.
- **Compaction.** Preserve decisions and verified tool outcomes across rounds. [164](compaction-quality/README.md) informed the 8,000-token summary ledger. That runtime data is independent of the project tracker. [Background preparation](../../internal/engine/embedded/compact_background_test.go) stays opt-in because a discarded summary costs a request. A ready summary must preserve the live tail.
- **Side questions.** `/btw` keeps bounded follow-ups in the open panel, with no tools, fork or saved continuation. Closing cancels and drops the chat. The provider still sees the submitted text and excerpt. [Isolation tests](../../internal/engine/embedded/side_isolation_test.go) check the next request, history and forks.
- **Headless work.** Scripts need [predictable answers and failures](../../cmd/uah/exec_script_test.go). A completed goal has one final answer. A paused or exhausted run cannot claim success.

## Performance

Optimize the whole operation before changing representation. A faster decoder that holds every history open can make a group of workers worse. [Performance evidence](performance.md) separates startup, browsing, first answer, active CPU and idle memory. The [agent benchmark](agent-tuning.md) also checks task outcomes, model time and cost. Preserve correctness and compare like inputs before adopting a shortcut.

## Open choices

Use the original options in each record. A proposal in an older design carries no implementation authority.

- **Identity and workspace.** Reopening a conversation must preserve who receives its history and which directory grants apply. [190](../ledger/LEDGER.md#190--multiple-logins) and [191](../ledger/LEDGER.md#191--git-worktrees) explore the boundaries. Existing [worktree grants](../../internal/session/grants.go) confer no session migration.
- **Product scope.** The current name stands pending [116](../ledger/LEDGER.md#116--a-new-name-for-uah). [Audio](gpt-6-3.md#open-audio-input) is catalog evidence only. Grouped skills remain [research](189-mcp-upgrade/research.md).
- **Policy.** The [later choices](../ledger/LEDGER.md#later) include hook precedence, Codex home sharing and legacy environment warnings. Reopen them only with the relevant behavior and its consequences in view.
