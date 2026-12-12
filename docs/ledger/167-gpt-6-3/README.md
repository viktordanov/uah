# 167 · GPT-6.3 Astra and Codex 0.177

The folder of ledger item 167 ([LEDGER.md](../LEDGER.md#167--gpt-63-astra-and-codex-0177)): what was built for gpt-6.3-astra, what was checked against Codex, the real calls, and the decisions that are Open for the owner.

1. [What is built](#what-is-built)
2. [Checked against Codex](#checked-against-codex)
3. [Real calls](#real-calls)
4. [Persistent mode](#persistent-mode)
5. [The default model](#the-default-model)
6. [Open: audio input](#open-audio-input)
7. [The base prompt](#the-base-prompt)
8. [Other differences found](#other-differences-found)

The Codex references are `rust-v0.169.0` (d32063f96c), `rust-v0.177.1` (68bee04c62, the latest release on 2026-12-12), and `main` at b464174278 (2026-12-11). File and line references are to `main` unless a tag is named. The [persistent mode](#persistent-mode) build was checked again at `main` d5532b08a1 (2026-12-11); its design record cites that commit.

## What is built

- **The login lists gpt-6.3-astra.** uah asks the ChatGPT backend for its models as `client_version=0.177.1` (`models.CodexClientVersion`). The backend hides a model whose `minimal_client_version` is above the client's: gpt-6.3-astra has 0.177.0, and with 0.169.0 the list had 8 visible models without it.
- **The bundled catalog is the backend's list of 2026-12-12.** gpt-6.3-astra leads it (priority 1). The backend also hides gpt-5.6-sol and gpt-5.6-terra now, and calls gpt-6.2-astra "Previous generation".
- **Persistent mode is built** (below): `persistent` is a row of the `/model` picker on a model whose entry has the mode's texts, and `/model gpt-6.3-astra persistent`, `/effort persistent`, `--effort persistent`, `/config`, and the configuration file take it there. A model whose entry lists only levels that uah does not run gets a notice from the picker, `/model`, and `/effort`, and alt+, and alt+. do nothing.
- **A `gpt-6.3` profile row** (`internal/models/profiles.go`) with gpt-6.2's values. E1 was repeated on gpt-6.3-astra (below). Before, gpt-6.3 matched the `gpt-` row, with the same values but no measurement.

## Checked against Codex

**The `/models` request.** From 0.169.0 to 0.177.1, `models-manager/src` and `codex-api/src/endpoint` add four `orbit_*` originators and dispatch telemetry. `models-manager/src/manager.rs` changes how the cache and the ETag are kept, not the request: a search of its diff for the client version, the query, the headers, and the URL finds only cache changes. Codex still sends its own version (`client_version_to_whole`). The refresh with 0.177.1 succeeded (below).

**The Responses request.** From 0.169.0 to 0.177.1:

- `codex-api/src/common.rs`: `request_country`, omitted by default, and private connector `tool_results` on the WebSocket frame.
- `core/src/client.rs`: the request headers `x-codex-exclude` (`tools,usage.attribution`) and `x-codex-exclude-stream-fields` (`delta.sequence_number,reasoning.added.encrypted_content`), which remove fields from the event stream, and W3C trace headers. The installation ID header was already in 0.169.0.
- `codex-api/src/requests/headers.rs`: a turn-metadata header for realtime voice calls.

Each is optional. The real calls below ran with none of them.

**The catalog entry.** In Codex's `models.json` on `main`, gpt-6.3-astra differs from gpt-6.2-astra in these fields:

| Field | gpt-6.2-astra | gpt-6.3-astra |
| --- | --- | --- |
| `input_modalities` | text, image | text, image, audio |
| `supported_reasoning_levels` | low to ultra | low to ultra, then `persistent` ("Keep working on long-running tasks") |
| `priority` | 3 | 1 |
| `minimal_client_version` | 0.166.0 | 0.177.0 |
| `model_messages.instructions_template` | 26k characters | 18k characters |
| `model_messages.persistent_instructions` | null | 5,472 characters |
| `model_messages.persistent_turn_budget` | none | 24 hours, renewed every 12 hours |

Also changed: `model_messages.confirmation_policies` (`browser_use`, `computer_use`) grew from 11,949 to 16,976 characters, and two fields are new and null (`multi_agent_tools_in_code_mode`, `code_mode_all_tools_schema`). uah reads none of these. The other fields are equal: the 272,000-token window (872,000 maximum), `tool_mode` `code_mode_only`, `use_responses_lite`, the WebSocket preference, `supports_reasoning_effort_updates`, verbosity `low`, and `multi_agent_reasoning_effort` `xhigh`. The live list gives gpt-6.3-astra the default effort `medium`; Codex's `main` file says `low`. uah uses the live list.

## Real calls

All calls were on 2026-12-12, on the owner's login, in a scratch workspace, with `--ask never` and without `--yolo`.

| Call | Binary | Result |
| --- | --- | --- |
| "Reply with exactly: OK" | installed v1.20.2 | OK. The backend serves gpt-6.3-astra to client 0.169.0 on `/responses`; only the list hid it |
| `uah models --refresh` | this branch | 9 visible models, gpt-6.3-astra first |
| A search over 8 files with `cat`, effort medium | this branch | Correct, 11 tool calls (9 in parallel), 4 turns, 65,204 input tokens |
| The same kind of search, effort high, `model_auto_compact_token_limit = 15500` | this branch | Correct after a remote compaction in the middle of the turn (22,111 to 13,935 tokens) |
| A 3 by 3 PNG grid, read with ViewImage | this branch | Correct: "(1,1) red; (2,2) blue; (3,3) green" |
| A remainder puzzle without tools, effort high | this branch | Correct (346), 60 reasoning tokens reported |
| E1 with `tools/compactprobe -model gpt-6.3-astra` | this branch | 11 requests; see below |

**E1 on gpt-6.3-astra** (as [E1 on gpt-6.2](../../design/compaction-strategies.md#e1-provider-checks-2026-12-02-gpt-62-astra-12-requests-toolscompactprobe)):

| Request | Input | Cached | Reasoning items counted |
| --- | --- | --- | --- |
| Control, unchanged | 3,896 | 2,432 | 518 + 307 |
| Outputs stubbed in place | 1,073 | 0 | both removed, `prefix_mismatch` |
| Call and output pairs deleted whole | 1,727 | 0 | none removed |
| Reasoning items deleted | 3,071 | 0 | none sent |
| A call without its output | refused | | `No tool output found for function call` |

The reasoning results are those of gpt-6.2: a stub in place loses the later reasoning, and whole pairs deleted keep it. One number differs: without reasoning items, the request had no cached tokens here, against 2,304 on gpt-6.2. Old reasoning counts as input: 825 tokens for the 823 that the turn reported. The encrypted size of a reasoning item is about 2,600 bytes plus 9 bytes a token on three items (7,204 bytes for 518 tokens, 5,388 for 307, 3,128 for 60). This is too few items to replace B3's 32 bytes a token from six sessions, so the row keeps 32. The value is used only for an item whose response did not report its reasoning tokens.

## Persistent mode

**What Codex does.** `persistent` is a mode, not a level of effort:

- The request sends effort `disabled`: `protocol/src/openai_models/reasoning_effort.rs:36-37`, there since 56a8470aa0 (2026-09-05), also in 0.169.0.
- Two developer messages turn the mode on. `<persistent_mode>` carries the catalog's `persistent_instructions` (`core/src/session/world_state.rs:433`, `core/src/context/world_state/persistent_mode.rs`). The template names Codex's approval tool and `send_user_message_async`, which uah does not have.
- Each root turn gets a time budget: `<developer_instructions>` with the catalog's budget text, then "The task deadline is {{ deadline }}." (`core/src/session/world_state.rs:657-671`, `core/src/session/time_reminder.rs:162`). The deadline is 24 hours after the turn starts and is renewed after 12 hours. This came in 6b9b9fd8dd (#66740, 2026-12-10), on 0.177.1 as 2a6e352ca2.
- Subagents do not get it: `core/src/session/step_context.rs:84-90`.
- It has no rank among the levels (`core/src/session/model_catalog_settings.rs:82`). On a model without it, Codex falls back to the model's default (line 52).
- The `reasoning` object of the request has only `effort`, `summary`, and `context` (`codex-api/src/common.rs:284-294`). The deadline is message text, not a request field. Codex's source has no `reasoning.experimental.persistent.deadline`, which a third-party post names.
- Codex's TUI shows it as a normal row of the effort menu, "Persistent" with the catalog's description: the menu lists every level the catalog gives (`tui/src/chatwidget/model_popups.rs:556-565`, the label at line 758), and only max and ultra go under "More reasoning…" (lines 741-745).

**Decided: build it as Codex does** (owner, 2026-12-12). Built: see the [design record](../../design/persistent-mode.md), which has Codex's behavior at `main` d5532b08a1 and rust-v0.177.1 with file and line references, the design, the changes to the catalog's text for uah's tools, and what is left open.

- The request sends effort `disabled`; the session sends Codex's developer messages: the instructions when the mode turns on (with the replacement notice when other instructions may be in force), the removal notice when it turns off, and each run's budget, with a deadline 24 hours after the run starts, renewed after 12 hours. A change of effort or model during a run sends them into the run.
- Only a root session runs it. A subagent runs its model's default effort, a `spawn_agent` call with `persistent` gets an error (`TestAgents_SpawnRefusesPersistent`), a fork of a persistent parent turns the copied instructions off, and the advisor runs at its model's default. A model whose entry lacks the mode runs at its default effort, with a notice.
- Adaptive effort and effort updates leave it alone, as at ultra. A compaction keeps the instructions and the last budget; a resume knows what the history holds (the sidecar); a rewind sends them again in full.
- The catalog's text names Codex tools (`update_up_next`, `sleep`, `send_message_to_user_async`, `clock.curr_time`); `persistent.Adapt` replaces or removes them, each change listed in the design record.

**Real calls** (2026-12-12, the owner's login, a scratch workspace, `--ask never`, without `--yolo`, through a recording proxy):

| Call | Result |
| --- | --- |
| `uah exec -m gpt-6.3-astra --effort persistent`, a three-file task with a check | DONE, 4 requests, 16.7 s. Each request had `reasoning: {"effort": "disabled", "summary": "auto"}`, the `<persistent_mode>` instructions, and the budget with "The task deadline is 2026-12-12 23:36:12 UTC." (24 hours after the start) |
| The same session resumed, `model_auto_compact_token_limit = 19000`, one more step | DONE2. The resumed run sent only its own budget (deadline 23:36:41); the instructions were not sent again. A remote compaction ran in the middle of the run, and the two requests after it carried the instructions and the new budget once each, at `disabled` |
| Both again after the review fixes: a sum over a file, then resumed with one more step | SUM=15, then SUM=21, 8 requests, all at `disabled`. The resumed run sent only its budget; a remote compaction in the middle of it kept the instructions and the latest budget once each |

**Open** (in the design record): Codex's current-time reminder and `sleep` tool, which its mode turns on; a `configuration_update` with `disabled` on a model that takes effort updates; local compaction's summary at `disabled`.

## The default model

uah's default on openai-codex was gpt-6.1-sol when the login listed it, else gpt-6-sol (`app.DefaultCodexModel`, from Codex `rust-v0.159.1`). Codex's default is the first model of the login's list that the picker shows (`mark_default_by_picker_visibility`, `protocol/src/openai_models.rs:1245`): gpt-6.2-sol for clients from 0.166.0 to 0.176, and gpt-6.3-astra with 0.177.1 on this login.

| Option | What changes | Against it |
| --- | --- | --- |
| A. Keep gpt-6.1-sol | Nothing | Two generations behind Codex. 500,000-token window against 272,000 |
| B. Pin gpt-6.3-astra, with gpt-6.1-sol as the fallback | One constant and the `--help` text | The next model needs a uah release again |
| C. Do as Codex: the first visible model of the login's list, with the pinned default when only the bundled list is known | `app.DefaultModel` | The default changes when OpenAI reorders the list, with no uah release |

**Decided: B** (the owner, 2026-12-12). `app.DefaultCodexModel` is gpt-6.3-astra. A login whose list lacks it gets gpt-6.1-sol (`app.PreviousCodexModel`) when the list has that, else gpt-6-sol (`app.FallbackCodexModel`); without a list from the provider, gpt-6-sol, as before. On openai the last fallback stays gpt-6-astra. The window is smaller: gpt-6.3-astra has 272,000 tokens, gpt-6.1-sol and gpt-6.2-sol 500,000. The API page names 1.05M for gpt-6.3, but the login's catalog does not.

## Open: audio input

`input_modalities` adds `audio` for gpt-6.3-astra. uah keeps no input modalities from the catalog and has no audio input. Nothing is built. Default taken: no audio.

## The base prompt

The new 18k-character `instructions_template` does not change what uah sends. uah sends its own prompt (`instructions.DefaultPrompt`), and `uah prompts init` writes Codex's gpt-6.1-sol prompt from `rust-v0.159.1` as the alternative. uah does not read `instructions_template` or `base_instructions` from the catalog.

## Other differences found

These are not changed by this item:

- **Ultra on the wire.** For effort `ultra`, Codex sends the model's `multi_agent_reasoning_effort` (`xhigh` on every gpt-6 model) and uses ultra for its own task delegation (`reasoning_effort.rs:12-35`, as in 0.169.0). uah sends `"ultra"` (`internal/engine/embedded/clients.go`). This is older than gpt-6.3 and applies to every gpt-6 model.
- **Optional stream headers.** uah does not send `x-codex-exclude` or `x-codex-exclude-stream-fields`. They make the event stream smaller. With Codex's `Exclude` policy, `x-codex-exclude` also removes `usage.attribution`, which uah reads for its tool tokens.
- **Codex 0.177.2 and 0.177.3** are tags without releases on 2026-12-12. uah uses 0.177.1.
