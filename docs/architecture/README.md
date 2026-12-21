# How uah runs a turn

<!-- memoria:export id="summary" -->
A uah session owns the conversation. The engine executes a run, and the terminal displays ordered events from the session.
<!-- /memoria:export -->

1. [Follow the request](#follow-the-request)
2. [Find the owning package and test](#where-to-look-next)

## Follow the request

```text
uah
|-- cmd/uah + internal/app       CLI, configuration and wiring
|-- internal/session             conversation, queue, permissions and events
|-- internal/tui                 pure state and rendering, effects in the shell
`-- internal/engine/embedded     product policy and in-process backend
    `-- github.com/viktordanov/uah-core (go.mod)
        |-- run/                 supervisor, locks, guards and event stream
        |-- harness/             coordinator, journal and durable operations
        |-- harness/llm/         provider defaults, clients and wire behavior
        `-- cmd/                 uagent and uah-core-runner
```

1. [CLI](../../cmd/uah/main.go) parses flags. [app.Setup](../../internal/app/setup.go) loads configuration and builds the engine. [Resolve](../../internal/app/resolve.go) selects effective settings without I/O. Compare inputs with the resolved value.
2. [Session.Submit](../../internal/session/session.go) hands work to the [session loop](../../internal/session/loop.go). One goroutine owns the queue, live run, settings and approvals. Send it messages. A pending setting can differ from the value applied to the live run.
3. [engine.Engine](../../internal/engine/engine.go) separates session policy from [embedded execution](../../internal/engine/embedded/wiring.go). Keep the implementation out of the session package.
4. The [TUI](../../internal/tui/README.md) reduces events and intents in `state`. The `bubble` shell performs I/O and runs effects. `render` draws state. Keep the reducer and renderer pure.

The supervisor (`uah-core/run/harness`), events (`uah-core/run/core`), coordinator and durable operations share one [module pin](../../go.mod). The standalone `uagent` command builds from core. The archived module’s forwarding prototype stayed on a local branch. See the [runtime boundary](../design/model.md#runtime-boundary) for ownership and [the migration](../design/196-runtime/README.md) for the old import paths.

<!-- memoria:import src="../../internal/engine/README.md#summary" -->
The embedded engine runs uah-core's packages inside uah, so messages, model, effort, fast mode, and the permission mode reach a live run. It keeps uagent's guards, session lock, and run records, applies the command rules, and writes the runner's own session files.
<!-- /memoria:import -->

## Where to look next

| Symptom | Follow the data | First test |
| --- | --- | --- |
| Different behavior between runners | Compare the [embedded wiring](../../internal/engine/embedded/wiring.go) with the standalone runner at the [core pin](../../go.mod). Check [recovery](../design/model.md#conversation-and-recovery) with the same input. | [`TestEmbedded_MatchesTheRunner`](../../internal/engine/embedded/embedded_test.go) and [`TestEmbedded_CommandRecoveryAcrossRunners`](../../internal/engine/embedded/recovery_parity_test.go) |
| Stale model instructions | [Discovery](../../internal/instructions/README.md) → [prepared context](../../internal/contextprep/README.md) → [request updates](../../internal/engine/embedded/prepare.go). Inspect the scripted provider’s next request. | [`TestPreparedContextTransitions`](../../internal/engine/embedded/prepared_transition_test.go) |
| A child gets the wrong permissions | Trace the applied mode through [approval](../../internal/approval/README.md), [sandbox](../../internal/sandbox/README.md) and [child setup](../../internal/agents/README.md). | [`TestAgents_PendingModeDoesNotReachAChild`](../../internal/agents/mode_test.go) |
| A result disappears after summary | [Recorded tool outcomes](../../internal/engine/embedded/toolfacts.go) feed [compaction](../../internal/compaction/README.md). Verify the terminal result and its call ID. | [`TestEmbedded_ToolFactsAcrossCompactions`](../../internal/engine/embedded/toolfacts_test.go) |
| An MCP tool is missing or unexpectedly visible | Check [server selection](../../internal/mcp/catalog.go), the [filtered run catalog](../../internal/engine/embedded/mcptools.go) and [model support](../../internal/engine/embedded/mcpsearch.go). Follow the raw server and tool identity through approval. | [`TestEmbedded_MCPDiscoveryThenApproval`](../../internal/engine/embedded/mcpsearch_test.go) |
| History looks wrong | [Session files](../../internal/sessionfile/README.md), run records and sidecars are authoritative. [SQLite](../../internal/store/README.md) is rebuildable. [Paging](../../internal/session/pages.go) controls what the UI loads. | [`TestHistoryPageAfterClearIsDiscarded`](../../internal/tui/state/historypage_test.go) |
| A cache stays on disk | [Pruning](../../internal/session/prune.go) previews eligible outputs. Check the owning session’s lease, pin and last use. Test deletion only on fixtures. | [`TestPruneCachesAgeBudgetAndReuse`](../../internal/session/prune_internal_test.go) |

Use the [package map](../../README.md#code-map) for contracts. Check [import directions and exceptions](../documentation/architecture.md#import-directions) before introducing a dependency.
