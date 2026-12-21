# Package and engineering rules

Use these rules when a change crosses a package boundary. The [project model](../design/model.md) explains the decisions. [Trace a turn](../architecture/README.md) for the execution path and [look up a package](../../README.md#code-map) for its contract.

1. [Where a change belongs](#packages)
2. [Which imports are allowed](#import-directions)
3. [How to name and test it](#naming)
4. [Where exceptions apply](#exceptions)
5. [How to keep a change small](#size-and-complexity)

## Packages

Read the graph from the outside in. Paths below `internal/` omit that prefix. The folders describe the implementation, so a new package does not need a second catalog entry here.

| Layer | Responsibility |
| --- | --- |
| `cmd/uah` and `app` | The command chooses a frontend. `app.Resolve` picks settings without I/O, `Explain` reports their sources and `Setup` loads files and constructs the engine. |
| `tui` | `term` owns the terminal, `bubble` performs effects, `composer` edits input, `state` reduces events and `render` draws rows. |
| `session`, `agents` and `store` | One session goroutine owns its queue, settings and live run. Children use the parent’s engine. SQLite indexes the session’s files. |
| `engine` and `engine/embedded` | The interfaces carry run options and events. The embedded backend wires the runtime to uah’s tools, policy, context preparation, compaction, forks and rewind. |
| Policy and data packages | Configuration, instructions, approval, rules, hooks, sandbox, tools, usage and model logic. `sessionfile` reads the documented format and `lineio` lends buffered lines. |
| `testing/` and `tools/` | Scripted providers, real and fake runners, MCP fixtures and measurements are outside the product. |

## The shared runtime

[Core](https://github.com/viktordanov/uah-core) owns the coordinator, operations, storage, Responses clients and supervisor. The [196 migration](../design/196-runtime/README.md) records the package move and license split. The old module never published its forwarding prototype. Both standalone commands build from core. See [notices](../../THIRD_PARTY_NOTICES.md).

Make shared changes in core first. Compare the standalone runner and embedded backend with [the same script](../../internal/engine/embedded/embedded_test.go) and [compare provider requests](../../internal/engine/embedded/clients_test.go). Follow the [pin procedure](../releasing.md#2-pin-and-test) before integrating. Keep the product free of runtime copies and local replacements.

## Import directions

Inspect direct imports with `go list -f '{{.ImportPath}}: {{.Imports}}' ./...`. Test-only helpers can cross boundaries.

1. Leaves such as `lineio`, `patch`, `rules`, `sandbox`, `engine/codexauth`, `tui/composer` and `tui/render/markdown` import no uah package. Readers such as `history` and `sessionfile` can use `lineio`.
2. Domain packages depend only on leaves and other domain code. Keep `approval`, `config`, `contextprep`, `compaction`, `mcp`, `models` and `toolpolicy` independent of session, engine implementations, app wiring and the TUI.
3. `engine` uses domain types. It never imports its implementation, `session` or `app`. `session` reaches execution through `engine.Engine`. Keep `engine/embedded`, `config`, `app` and the TUI out of `session`.
4. Only `app` and dedicated harnesses (`compaction/evalrun`, `tools/perf`) wire `engine/embedded`. `agents` and `store` can build on `session`. `home/migrate` uses `store` to move the index.
5. The terminal layer imports no other uah package. Keep ultraviolet in `term/uv.go`. `state` can read session and event types, `render` can read `state`, and `bubble` can use both. Keep all I/O in the shell or terminal.
6. Only `app` and `cmd/uah` assemble the product. No other internal package imports `app` or `cmd`. `app` stays independent of `tui`. Product packages never depend on `testing/` or `tools/`.

Existing exceptions to revisit with the relevant code:

- `engine/embedded` uses `session` for shared conventions including input origins, child IDs and adaptive effort, and `config` for skill discovery.
- `engine.ToolOutputFromItem` decodes journal lines, a responsibility shared with `sessionfile`.
- `cmd/uah` reaches the embedded engine through `compaction/evalrun` for the hidden evaluation command.

## Naming

- A package name is one lower-case word for what it holds, never `util` or `common`. A package that ports a Codex feature keeps Codex's name for it (`patch` for `apply_patch`, `rules`, `codereview` for `/review`).
- When two packages could share a name, the narrower one carries the qualifier: `contextusage` (the context window) beside `usage` (the plan's limits), and `codereview` (`/review`) beside `review` (the auto-reviewer). An importer that needs both aliases the general one by its meaning, as `app` imports `usage` as `planusage`.
- A file is named after its concern. Files that pair up are named for the side each holds: `compactremote.go` is the compactor's side of remote compaction, `remotecompact.go` the transport's.
- Events are named for what happened (`RunStarted`, `InputQueued`), TUI intents for what the user asks (`ToggleDetails`, `PickerMove`), and effects start with `Eff` (`EffSteer`).
- Error variables are `Err…` and error types `…Error` (golangci-lint's `errname`).
- Tests live in the external `<pkg>_test` package. A file that tests unexported code is named `*_internal_test.go`. Test helpers shared across packages go in `<pkg>test` (`modelstest`) or under `testing`.

## Rules

- `internal/tui/state` and `internal/tui/render` do no I/O; effects are values the shell runs.
- Session state is owned by the session goroutine; other goroutines talk to it through messages.
- Files are the source of truth for state: the runtime's session files, uagent's run records, and uah's sidecars; the SQLite index can be rebuilt from them (see [state](../design/state.md)). A run that fails to save its session file ends failed.
- Wrap errors with `fmt.Errorf("failed to <action>: %w", err)`, and log with `slog` instances to stderr or the TUI log file, never the global logger.
- Test through real code paths: `fakellm`, uagent's fake runner, the real `uah-core-runner` built from go.mod, and real sandboxes, instead of mocks. A fake behind a seam interface, such as `internal/session`'s fake `engine.Engine`, is allowed.
- No test reads the user's `~/.uah` or `~/.codex`, or takes their settings from the environment. A package whose tests can reach uah's home (`internal/home`, directly or through `internal/config` and `internal/app`) runs them through `harnesstest.IsolatedMain`, which sets `UAH_HOME`, `HOME`, and `CODEX_HOME` to a temporary directory, clears `home.Variables`, `XDG_CONFIG_HOME`, and `XDG_STATE_HOME`, and keeps Go's own folders (`GOPATH`, `GOMODCACHE`, `GOCACHE`, `GOENV`) where they were; `cmd/uah`'s `TestMain` calls the same `harnesstest.Isolate`, and the perf harness does the same.

## Exceptions

- **Codex's own messages.** Where uah ports a Codex feature, its errors keep Codex's text, so a model trained on Codex reads them as it expects: `internal/patch`'s messages, `models.UnavailableError` for `spawn_agent`, and `codexauth.ErrLoginExpired` (capitalized, with a `nolint:staticcheck`).
- **Errors passed on unchanged.** A function returns its callee's error unwrapped when the callee already names what failed or the caller wraps it, such as a transport's `RoundTrip`, a store's own errors, and `tomledit.Write`; a comment on the return says so. Errors written for the user as they are (`the edited configuration does not parse`) and sentinel annotations do not start with "failed to".
- **Diagnostics on the run's stderr.** The embedded engine writes the run's diagnostics with `fmt.Fprintf` to the stderr its harness gives it, which uagent saves as the run's `stderr.log`: a failed run's error, a `model_attempt` line per model request, and sandbox warnings. That file is a record of the run, not a log; the agent benchmark reads it.
- **Terminal output.** `cmd/uah` prints to the terminal, and `internal/tui` draws to it, on purpose.
- **Dispatch switches.** The functions under [Size and complexity](#size-and-complexity) exceed the complexity target.

## Size and complexity

Aim for one concern per file, about 400 lines per file and cyclomatic complexity around 15 or less. CI’s [lint configuration](../../.golangci.yml) enforces 20 and rejects unused exemptions. Straight setup code has no hard length limit.

Keep a closed dispatch table together when splitting it would scatter one decision. Find the exact exceptions with `git grep -n 'nolint:gocyclo' -- cmd internal`. These include session commands, TUI reduction, input and rendering, the patch state machine and the CLI printer. Explain exceptions at the function. Lint for Darwin and Linux because the sandbox has platform-specific files.
