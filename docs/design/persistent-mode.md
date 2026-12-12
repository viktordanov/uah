# Persistent mode (effort `persistent`)

Status: built (ledger item 167). The package READMEs hold the current contract: [internal/persistent](../../internal/persistent/README.md), [sessions](../../internal/session/README.md#persistent-mode), the [engine](../../internal/engine/README.md#adaptive-effort), and [models](../../internal/models/README.md). This record keeps the research and the decisions.

1. [What Codex does](#what-codex-does)
2. [The design](#the-design)
3. [Changes to the catalog's text](#changes-to-the-catalogs-text)
4. [Decisions](#decisions)
5. [Real calls](#real-calls)
6. [Open](#open)

## What Codex does

Checked against Codex `main` at d5532b08a1 (2026-12-11). The release `rust-v0.177.1` (68bee04c62) has the same `persistent_mode.rs`, `time_reminder.rs`, `step_context.rs`, and `reasoning_effort.rs` (no diff between the tag and `main`). Paths are under `codex-rs/`.

- **The request.** Effort `persistent` goes on the wire as `reasoning.effort = "disabled"` (`protocol/src/openai_models/reasoning_effort.rs:36-37`). The deadline is message text, not a request field.
- **It is a mode, not a level.** It has no rank (`core/src/session/model_catalog_settings.rs:82`), so adaptive and stepped efforts never reach it. On a model whose catalog entry does not list it, Codex runs the model's default effort (line 52).
- **The catalog carries the text.** `model_messages.persistent_instructions` and `model_messages.persistent_turn_budget` with `instructions`, `deadline_template`, `budget_seconds` (24 hours), and `refresh_interval_seconds` (12 hours) (`protocol/src/openai_models.rs:631`, `645`, `665-681`). On the owner's login, only gpt-6.3-astra lists `persistent`; its texts equal those in Codex's `models.json`.
- **The mode's message** (`core/src/context/world_state/persistent_mode.rs`, `core/src/session/world_state.rs:433`). A world-state section renders `<persistent_mode>\n{instructions}\n</persistent_mode>` when the mode turns on. When other instructions were in force, the text starts with the replacement notice "These persistent-mode instructions replace all previously provided persistent-mode instructions." (lines 20, 114). When the mode turns off, the section renders the removal notice "The previously provided persistent-mode instructions no longer apply." (lines 21-22, 113). The section diffs against the history's last state, so nothing is sent while the state holds. Codex fills two slots in the text: `{{ approval_request_channel }}` and `{{ async_message_tool }}`.
- **The turn's budget** (`persistent_mode.rs:157-200`, `core/src/session/world_state.rs:657-671`). Each root turn in the mode gets `<developer_instructions>{budget instructions}</developer_instructions>\n\n{deadline message}`, where the deadline message is the template with `{{ deadline }}` set to the turn's start plus `budget_seconds`, formatted `%Y-%m-%d %H:%M:%S UTC` (`core/src/session/time_reminder.rs:155-175`, the format in `core/src/context/current_time_reminder.rs:20-22`). The section's key holds the turn ID, so each new turn sends the budget in full. After `refresh_interval_seconds`, the first request of the turn gets `<developer_instructions>{deadline message} This replaces the previous task deadline.</developer_instructions>` with a new deadline (line 193; `time_reminder.rs:132`). When the mode turns off, the budget ends with "The previous reasoning budget and deadline no longer apply." (line 171).
- **Children.** A turn whose root capabilities are restricted (a subagent) gets no budget (`core/src/session/step_context.rs:84-90`, `world_state.rs:657`). The mode's section does not check this, so a Codex child at effort persistent gets the instructions without a budget.
- **Compaction** renders the full world state into the new context (`core/src/compact.rs:469`, `render_full_with_host_roster`), so the instructions and the current budget are in it at once.
- **A rollback** (`drop_last_n_user_turns`, `core/src/context_manager/history.rs:1213`), like a replaced or compacted history (lines 1120, 1147, 1192), clears the world-state baseline, and the next turn renders the full state again (lines 166-176).
- **Effort updates.** A model that takes `configuration_update` items gets one carrying `disabled`: the update's effort goes through the same mapping (`core/src/session/reasoning_effort.rs:160`).
- **What keeps a turn going.** Nothing beyond the text. Codex has no forced continuation: the rollout-budget work gate is all no-ops (`core/src/rollout_budget/work_gate.rs`), and a turn runs while the model calls tools, with compaction in the middle of the turn when the window fills. The mode also turns on two defaults (`time_reminder.rs:19-40`, `apply_persistent_defaults`): a `<current_time_reminder>` before each request, and a `sleep` tool (`core/src/tools/handlers/sleep.rs`, at most 12 hours, cut short by new input).

## The design

**Who decides.** The session does (`internal/session/persistent.go`). The mode is on when the session is a root session, its effort is `persistent`, and its model's catalog entry has the mode (`models.Model.PersistentMode`: the level listed and the instructions present). The app gives the session the models' modes through `session.Options.Persistent` (`internal/app/persistent.go`), from `models.Manager.Persistent`, with the text adapted to uah's tools (`persistent.Adapt`). `Manager.Persistent` reads only the list loaded for the session's login and base URL, else the bundled entry, never another login's cache, since its text goes to the model.

**The wire.** The engine's switcher has a `persistent` variant beside `ultra` (`internal/engine/embedded/adapter.go`). The client sends `reasoning: {"effort": "disabled", "summary": "auto"}` (`clients.go`); the runner, which knows only the ranked levels, holds `high` as a placeholder that no request carries. At persistent the adaptive router does not lower the effort, `configuration_update` items are left out as at ultra, and the direct calls (local compaction summary, auto-review, advisor) go at their own effort.

**The messages.** They are developer messages, in Codex's words (`internal/persistent`):

| When | What the session sends |
| --- | --- |
| A run starts with the mode on, and the history has no instructions | the instructions |
| The history may hold other instructions (after a rewind, or a fork of a persistent parent) | the instructions with the replacement notice |
| A run starts with the mode off, and the history has instructions | the removal notice |
| Each run with the mode on | the run's budget, deadline 24 hours after the run starts |
| A run starts with the mode off, and a budget was sent | "The previous reasoning budget and deadline no longer apply." |
| 12 hours into a run | the renewal, with a new deadline |
| The effort or model changes during a run, and the run takes it | the messages above, into the live run; a budget from the run's start, the new model's budget in place of the old one, or the end of the budget on a model with the mode and no budget |

A uah run is Codex's turn: one user message and the work after it. The messages go before the user's message, so a rewind to it keeps them, as it keeps the prepared context.

**What the history holds.** The session tracks it from the messages the runner recorded (`core.DeveloperMessage`), not from what it sent: a message that a run never recorded (the run ended first, or takes no live input) goes again with the next run if it is still needed. The state is in the sidecar (`persistent`), so a resumed session knows it. A rewind may cut the messages, so the state becomes unknown and the next run says everything again with the replacement notice, as Codex renders the full state when the baseline is lost.

**Compaction** (`compaction.Developer`, `internal/compaction/keep.go`). The developer messages that a compaction covers are dropped, so the request after it would lose the mode. The kept developer messages now end with the mode's current state in full form (`persistent.Kept`): the instructions while they are in force, and the last budget with the last deadline, renewals included. This matches Codex's full render after a compaction. Both local and remote compaction are covered (`TestPersistent_Compaction`).

**Subagents and the advisor.** A subagent never runs the mode. A child that opens at effort `persistent` (inherited from the parent's live settings) runs at its model's default, and its session says so; a `spawn_agent` call that asks for it gets an error. A fork of a parent whose history has held the mode's messages copies a history that may hold them, so its first run sends the removal notices (`Options.InheritsPersistent`, from the parent's `engine.LiveSettings.PersistentHistory`). The parent's history decides, not its effort: the user may have turned the mode off while the spawning request was out, before the removal reached the history. The advisor, run from a persistent session, uses its model's default effort, and its transcript leaves out the mode's messages.

**A model without the mode.** `--effort persistent`, the configuration file, `/effort`, `/model`, or a model switch at effort persistent on a model whose entry does not have the mode: the session runs the model's default effort from the catalog (else `high`) and says so in a notice. So does a run whose model lost the mode since the last run (a refreshed list): the session settles the effort before each run, so no request goes at `disabled` without the instructions.

**The TUI.** The `/model` picker shows "persistent" as a row like the others, with the catalog's description, only on a model whose entry has the mode. `/effort persistent` and `/config` take it on such a model. alt+, and alt+. step among the ranked levels; from persistent they step from high. The transcript shows the messages as short notices ("persistent mode on", "persistent mode off", the budget, the renewal).

## Changes to the catalog's text

The instructions name Codex tools that uah does not have. `persistent.Adapt` changes the text, with each change a fixed string replacement that does nothing when the text changes upstream (`internal/persistent/adapt.go`, tested against the bundled entry):

| Codex text | uah text | Why |
| --- | --- | --- |
| `{{ approval_request_channel }}` | (empty) | Codex fills it with " via tool" only when its approval-request tool exists; uah has none |
| `{{ async_message_tool }}` | `commentary` | uah has no asynchronous message tool; the model's commentary channel is what reaches the user |
| "use `functions.send_message_to_user_async` when available, or commentary otherwise," | "use commentary" | the same tool |
| The paragraph that starts "Call `update_up_next` before sleep." | removed | uah has neither `update_up_next` nor `sleep` |
| (budget) "You can use clock.curr_time to check current time after long periods of thinking." | "You can run `date -u` to check the current time after long periods of thinking." | uah has no clock tool; the shell has `date` |

The rest of the text, including the automations and the rules for the user's attention, stays as Codex sends it.

## Decisions

- **The session owns the messages, not the engine.** The session already sends the run's notes and the prepared context, knows when the effort changes, and keeps the sidecar. The engine only needs the wire variant.
- **The budget's clock is the run's.** Codex anchors the deadline at the turn's start; uah at the run's start. A budget sent into a live run takes the run's start, also when the run started at another effort, as Codex's next request in the turn would; after the refresh interval, it starts at the switch, as a renewal would.
- **The renewal is a timer, not a check on each request.** The session has no hook before each request. A timer at the refresh interval sends the renewal into the live run, which the next request carries, as Codex's first request after the interval does.
- **Subagents get nothing.** The owner decided it ("Subagents don't get it"). Codex sends a child the instructions without a budget.
- **A change the run does not take waits for the next run.** A change made while the run starts, or one the run refuses, reaches the next run, never the live one through a later change, and the notice says what waits. A model and its effort go only together: effort persistent waits while the run still sends another model, and a model without the mode waits while the run is still at persistent, since either would go at `disabled` without the mode.
- **No forced continuation.** Codex has none. uah has no wall-clock limit on a run (`TestSetup_NoWallClockLimit`), no turn limit, and compacts in the middle of a run, so a run keeps working while the model calls tools, as in Codex.

## Real calls

On 2026-12-12, the owner's login, a scratch workspace, `--ask never`, without `--yolo`, through a recording proxy:

| Call | Result |
| --- | --- |
| `uah exec -m gpt-6.3-astra --effort persistent "Reply with exactly: OK"` (wire only, before the messages) | OK; the request had `reasoning: {"effort": "disabled", "summary": "auto"}`, and the backend answered 200 |

The calls with the messages are recorded in the [167 README](../ledger/167-gpt-6-3/README.md#persistent-mode).

## Open

- **The current-time reminder and the `sleep` tool.** Codex's mode turns on a `<current_time_reminder>` before each request and a `sleep` tool. uah has neither; the adapted text points to `date -u` and leaves out the sleep paragraph.
- **Effort updates.** Codex sends a `configuration_update` with `disabled` to a model that takes them. uah leaves the items out at persistent, as at ultra, and sets the request's effort; the prompt cache is keyed on the request's effort, so a switch to and from persistent misses it once.
- **Local compaction's summary** runs at `compact_effort` or high, not at `disabled`. A remote compaction goes at `disabled`.
- **A Codex child at effort persistent** gets the instructions; a uah child gets nothing, by the owner's decision.
- **The switch and its messages are not one step.** A live switch changes the client at once, and the messages go through the run's inbox to the next turn request. A request already being built, or the effort-update fallback's retry of one, can go at `disabled` once before the instructions arrive (or at the old effort with them). The next request carries both. Making them one step needs the engine to own the messages; it was not worth it for one request (Codex review round 3, P1).
- **A child spawned by the live run gets the settings of the last change**, also a field that waits for the parent's next run, such as a mode chosen while the run was starting (`liveSettings` reads `current`, as before 167). The parent's run keeps what it took. Found while fixing the startup changes; not changed here.
- **A model whose effort fails.** A live change of model and effort sends the model first; if the run then refuses the effort (a stopped run, or a client that does not build), it has the new model at the old effort until the next run, and the event names the effort as waiting.
