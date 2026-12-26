<!-- memoria:section id="overview" files="cmd/uah/main.go cmd/uah/tool.go go.mod .github/workflows/memoria.yml .github/memoria-workflows/memoria.yml.json" -->
# uah

<p align="center">
  <a href="https://github.com/viktordanov/uah/actions/workflows/ci.yml"><img src="https://github.com/viktordanov/uah/actions/workflows/ci.yml/badge.svg" alt="CI"></a>
  <a href="https://github.com/viktordanov/uah/actions/workflows/memoria.yml"><img src="https://github.com/viktordanov/uah/actions/workflows/memoria.yml/badge.svg" alt="Docs checked by Memoria"></a>
  <a href="https://github.com/viktordanov/uah/releases/latest"><img src="https://img.shields.io/github/v/release/viktordanov/uah" alt="Release"></a>
  <a href="https://aur.archlinux.org/packages/uah-bin"><img src="https://img.shields.io/aur/version/uah-bin" alt="AUR"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/viktordanov/uah" alt="License"></a>
</p>

<p align="center"><img src="docs/assets/uah.png" alt="The uah TUI: a flaky test found and fixed with a diff, then two subagents reviewing in parallel" width="900"></p>

uah is a fully featured coding agent harness for the terminal, written in Go. It runs the agent loop in process on [uah-core](https://github.com/viktordanov/uah-core), executes the model's tool calls in the operating system's sandbox behind command rules and approvals, and keeps sessions on disk to resume, search, and rewind. It runs on a ChatGPT subscription through the Codex login, or on an API key ([providers and sign-in](#providers-and-sign-in)).

```sh
brew install viktordanov/tap/uah
codex login    # once, for the ChatGPT subscription
uah            # in a repository
```

uah runs on macOS and Linux, on arm64 and x86_64; there is no Windows build. It has a TUI, and `uah exec` and `uah review` for scripts and CI.

Contents:

1. [Features](#features)
2. [Where to start](#where-to-start)
3. [Get started](#get-started), with the [keys](#keys)
4. [Providers and sign-in](#providers-and-sign-in)
5. [Coming from Codex or Claude Code](#coming-from-codex-or-claude-code)
6. [Context preparation](#context-preparation)
7. [Configuration](#configuration)
8. [Development](#development), with the [code map](#code-map)
9. [License and acknowledgements](#license-and-acknowledgements)

## Features

- **[Context preparation](#context-preparation):** Markdown modules supply the session’s shell, sandbox, Git and instruction facts. uah appends corrections as the work changes.
- **[Compact transcript](docs/guide.md#59-compact-transcript)** keeps your prompt in view, groups tool calls between updates, and can fold a finished run's work under one row above its final answer. Click a group, run or file edit to expand it, or press ctrl+t to see every call and diff.
- **[Sessions](docs/guide.md#51-resume-a-session)** stay on disk with a SQLite index. `uah resume` opens the picker before refreshing models. Use `uah resume <id>` to open a session directly, or `uah sessions --search` to find one. [Check disk usage](docs/guide.md#54-list-search-and-delete-sessions) with `uah sessions du`. Preview cleanup with `uah sessions prune --dry-run` and one of `--caches`, `--scratch` or `--usage-items`. The last option removes repeated per-item token counts from older logs after confirmation. You can [rewind](docs/guide.md#52-rewind-to-an-earlier-message) to an earlier message and recall prompts per folder with ↑ and ctrl+r.
- **[Subagents](docs/guide.md#33-subagents-and-agent-files):** Codex's multi-agent tools (`spawn_agent`, `send_input`, `wait_agent`), run in parallel in the background, with roles from Markdown or TOML agent files, per-subagent model and effort, and `fork_context`.
- **[Goals](docs/guide.md#32-goals):** `/goal <objective>` continues the agent until it marks the goal complete with `update_goal`, up to 16 goal turns in one run, within a token budget, a cap on continuations, and no-progress guards.
- **[Persistent mode](docs/guide.md#21-model-and-effort):** `-e persistent` or `/effort persistent` on gpt-6.3-astra runs Codex's persistent mode: Codex's instructions to keep working until the task is done and a 24-hour deadline for each run, renewed every 12 hours, kept through compaction and resume.
- **[Advisor](docs/guide.md#311-the-advisor):** an `advisor` tool the agent is prompted to call before a decision that is costly to undo, when it is stuck, and before it says a task is done, or at once when you ask (`/advisor ask`): a stronger model on the openai-codex subscription, or any command, such as [`claude -p`](docs/guide.md#claude-code-as-the-advisor) for a Claude model on your Claude subscription. Off until `[advisor]` sets one, or `/advisor <model>` picks one for a session on openai-codex.
- **[Instructions and skills](docs/guide.md#11-agentsmd-and-skills):** AGENTS.md from the project root down, with `@path` imports; skills from `.agents/skills`, `~/.uah/skills`, and `$CODEX_HOME/skills`, loaded by the model or by naming one as `$name`.
- **Tools:** Bash, with [background shells](docs/guide.md#39-background-shells) that tell the agent when they exit and [scripted tool calls](docs/guide.md#310-scripted-tool-calls) (`uah tool`), `apply_patch` with diffs in the transcript, `view_image`, [questions with options](docs/guide.md#31-the-agents-questions) (`request_user_input`), the provider's hosted [web search](docs/guide.md#36-web-search), and [MCP servers](docs/guide.md#12-mcp-servers) over stdio and streamable HTTP with OAuth, resources, and prompts. Optional servers share a 250 ms wait unless explicitly requested. Enable [MCP tool search](docs/configuration.md#64-tool-search-tool_search) to keep large, rarely used tool definitions out of the initial prompt.
- **[Computer use on macOS](docs/guide.md#312-computer-use-on-macos)** (experimental): start `uah --computer-use` to inspect and interact with Mac apps through Codex's desktop runtime. Choose one action, this session or all sessions for each app, then press Enter to confirm. To use `uah tool call computer_use`, a foreground Bash command must explicitly request desktop access before launch.
- **[Sandbox and approvals](docs/guide.md#41-permission-modes):** Seatbelt on macOS and bubblewrap on Linux; read-only, workspace, and auto modes on shift+tab, with yolo when uah starts with `--yolo`; [command rules](docs/guide.md#42-command-rules) as Starlark `prefix_rule` entries; an auto-reviewer that decides escalations in auto mode.
- **[Compaction](docs/guide.md#38-compaction-and-context)** trims old tool output first. OpenAI providers can compact the conversation directly. Other providers summarize it with a ledger of changes, failures and skills. `/context` shows what fills the window. Try `UAH_BACKGROUND_COMPACTION=on uah` to prepare a summary early. Unused summaries can cost tokens.
- **[Hooks](docs/guide.md#13-hooks):** Claude Code's contract (JSON on stdin, exit 2 blocks) for ten events, from `SessionStart` to `PermissionRequest`; project hooks run only after `uah hooks trust`.
- **[Headless](docs/guide.md#6-headless-uah-exec):** `uah exec` supports JSONL progress, `--goal` for a single final answer across continuations, `--subagents on|off`, `-o` for the answer file, `--ephemeral`, and a tool policy (`--tools`, `--deny-tools`); [`uah review`](docs/guide.md#37-diff-and-review) runs `/review`'s read-only reviewer, with your instructions for any target, and saves the findings under **Reviews** in `uah resume`. Scripts can continue with `uah exec -s`. Use `--strict` to flag incomplete or unverified answers in CI.
- **[Program status](docs/guide.md#57-status-for-the-terminal):** the TUI reports idle, working, blocked on an approval, a question, or a login, done, or failed, and each subagent's, as OSC 7501, for a terminal or a tool hosting it to show in a tab or a session list.
- **[Usage](docs/guide.md#23-plan-usage):** the ChatGPT plan's rate limits in the footer and `uah usage`, how much of each session's input the prompt cache served, and [`uah stats`](docs/guide.md#58-token-statistics): every session's tokens by day, week, month, model, workspace, or source.

> [!NOTE]
> The docs are kept in sync with the code by [Memoria](https://github.com/viktordanov/rs-memoria): CI fails when code changes and its README hasn't been reviewed.
<!-- /memoria:section -->

---

<!-- memoria:section id="usage" files="cmd/uah/exec.go cmd/uah/stream_activity.go cmd/uah/main.go cmd/uah/models.go cmd/uah/run.go cmd/uah/review.go cmd/uah/reviewjson.go cmd/uah/reviewtext.go cmd/uah/resume.go cmd/uah/sessions.go cmd/uah/sessionsdu.go cmd/uah/sessionsprune.go cmd/uah/usageprune.go cmd/uah/sessionsrm.go internal/app/sessionid.go internal/app/resumed.go cmd/uah/tui.go cmd/uah/tuiconfig.go cmd/uah/print.go cmd/uah/completion.go cmd/uah/doctor.go internal/app/doctor.go internal/app/doctorchecks.go cmd/uah/flags.go cmd/uah/prompts.go internal/images/images.go internal/images/store.go internal/images/paths.go internal/images/clipboard/clipboard.go internal/images/clipboard/macos.go internal/images/clipboard/linux.go internal/images/clipboard/write.go internal/app/usershell.go internal/usershell/usershell.go internal/usershell/record.go internal/usershell/capture.go cmd/uah/usage.go internal/app/planusage.go cmd/uah/exit.go internal/codereview/codereview.go internal/codereview/output.go internal/codereview/recovery.go internal/codereview/display.go internal/codereview/validity.go internal/gitdiff/diff.go internal/gitdiff/refs.go internal/gitdiff/review.go internal/gitdiff/reviewgit.go internal/gitdiff/reviewmodules.go internal/gitdiff/reviewlines.go internal/history/history.go internal/history/recorder.go" -->
## Where to start

- **Trying uah for the first time:** [Get started](#get-started), then the [keys](#keys).
- **Choosing a provider, or signing in:** [providers and sign-in](#providers-and-sign-in).
- **Moving from Codex or Claude Code:** [what carries over](#coming-from-codex-or-claude-code).
- **Doing one task**, such as resuming a session, setting a goal, or reviewing your changes: the [task guides](docs/guide.md).
- **Running it from a script or CI:** [headless mode](docs/guide.md#6-headless-uah-exec).
- **Teaching the agent about your project:** [context preparation](#context-preparation), and [AGENTS.md and skills](docs/guide.md#11-agentsmd-and-skills).
- **Changing a setting:** [configuration](#configuration), and the [reference](docs/configuration.md) for every key.
- **Changing uah itself:** [development](#development) and the [code map](#code-map).

---

## Get started

1. Install it:

   ```sh
   brew install viktordanov/tap/uah                                 # macOS and Linux
   yay -S uah-bin                                                   # Arch Linux (AUR)
   go install github.com/viktordanov/uah/cmd/uah@latest  # from source, Go 1.27.4 or later
   ```

   Or grab an archive from the [releases](https://github.com/viktordanov/uah/releases).

2. Sign in with `codex login`; uah uses your ChatGPT account and refreshes the login as Codex does. For an API key instead, see [providers and sign-in](#providers-and-sign-in).
3. Run `uah doctor`. It checks the login, sandbox, config, and MCP servers, and says how to fix anything that fails. The TUI logs to `~/.uah/logs/uah-tui.log`.
4. Start in a repository:

   ```sh
   cd ~/code/proj
   uah                                       # the TUI
   uah "Fix the failing test in pkg/foo"     # the TUI, starting with a prompt
   ```

   The TUI draws only what changed on the screen. Left open, it uses no CPU; while the agent streams an answer it uses about half the CPU of 1.8.4, and scrolling and typing a third and a quarter ([TUI design](docs/design/tui.md#framework-revised-our-own-terminal-layer)).

5. If you installed with `go install`, add shell completion (bash, zsh, fish, or pwsh):

   ```sh
   uah completion zsh > "${fpath[1]}/_uah"
   ```

### Keys

| Key | Does |
| --- | --- |
| enter | Send. While the agent works, it reads the message after its running tool calls, before its next model request. On an empty prompt, it sends the queued messages now, in order |
| ctrl+enter | While the agent works, send now: the model's response under way is dropped and asked for again with the message; running tool calls go on. Only where the terminal tells ctrl+enter from enter (kitty, Ghostty; in tmux, `set -s extended-keys on`); elsewhere it arrives as enter. While idle, as enter |
| tab | While the agent works, queue the message: it goes out when the run ends. While idle, send |
| ctrl+j, alt+enter, shift+enter | New line; ctrl+j and alt+enter work in every terminal, alt+enter on macOS where Option sends Meta. In tmux without extended keys, shift+enter arrives as enter and sends; see the [keys design](docs/design/keys.md) |
| esc esc | Interrupt; queued messages stay. While the agent is idle, on an empty prompt: go back to an earlier message and edit it |
| ↑ / ↓ on an empty prompt | Your earlier prompts in this folder, from this session and earlier ones; ↓ past the newest empties the prompt again. With messages queued, ↑ takes the last one back first |
| `/btw [question]` | [Ask on the side](docs/guide.md#313-side-questions) while the agent works. Enter asks a follow-up. Esc closes the panel and forgets the exchange. |
| ctrl+r | Search your earlier prompts; see [Reuse an earlier prompt](docs/guide.md#53-prompt-history) |
| `/` | Commands, such as `/model`, `/effort`, `/goal`, `/compact`, `/context`, `/diff`, `/review`, `/mcp`, `/agents`, `/status`, `/resume`, and `/new` |
| `@` | Mention a workspace file (fuzzy search) |
| ctrl+v, alt+v | Paste the clipboard's image, shown as `[Image #1]`; see [Attach images](docs/guide.md#34-images) |
| `$` | Complete a skill's name; a sent `$name` loads the skill for the turn. `[tui] skill_mentions = false` turns both off |
| ↑ / ↓, 1–9, n, enter, tab | When the agent asks questions: choose an option, pick one by its number, add a note, answer, and go to the next question; the last row takes your own words. A subagent's question (with `[questions] subagents`): esc skips it, ctrl+o shows that agent's transcript. See [Answer the agent's questions](docs/guide.md#31-the-agents-questions) |
| click ▶ or ▼ | Expand or collapse one group of tool calls or a file edit |
| ctrl+t | Switch between the compact view and all individual calls, full diffs, turns and token totals |
| ctrl+g | Edit the prompt in `$VISUAL` or `$EDITOR` (vim by default); the saved text comes back as the prompt, with its images. The draft file lives in `~/.uah/editor`, where sandboxed commands cannot reach it |
| a click on a file path | Peek at the file in an overlay over the session (esc closes it, `e` opens it in the editor, `o` with the system), or open it in `$VISUAL` / `$EDITOR` at its line or with the system's default app, as `[tui] file_links` says |
| drag, double click, triple click | Select transcript text, a word, or a line, and copy it to the clipboard. `[tui] mouse = false` leaves selection to the terminal |
| wheel, pgup / pgdn, end | Scroll the transcript; end returns to the bottom. Scrolled up, the screen stays on what you read while output arrives, and `New activity · ↓ Back to bottom · end` shows over its last row (a click on it returns too) |

The [TUI README](internal/tui/README.md) lists every key and command, and the [task guides](docs/guide.md) show them at work.

---

## Providers and sign-in

`provider` in the configuration, or `--provider`, picks the backend; `openai-codex` is the default.

| Provider | Sign-in | What only it has |
| --- | --- | --- |
| `openai-codex` | The ChatGPT subscription: `codex login` once; uah reads Codex's login and refreshes it as Codex does | The plan's usage in the footer and `uah usage` |
| `openai` | `OPENAI_API_KEY` | |
| `openrouter` | `OPENROUTER_API_KEY` | Every model OpenRouter serves, Claude's included |
| `fireworks` | `FIREWORKS_API_KEY` | |
| `ollama` | None: a local server at `http://localhost:11434/v1` | |

The two OpenAI providers also have priority processing (`/fast`), the hosted web search, and the provider's own compaction. Other providers compact with uah's summary, and have no web search.

uah has no Anthropic provider: Claude models work only with an API key, through OpenRouter. Signing in with a Claude subscription is not planned, because of Anthropic's policy on third-party tools; a provider for Anthropic's API, with an API key, may come later.

---

## Coming from Codex or Claude Code

uah reads what you already have, so a setup from Codex or Claude Code mostly carries over:

| You have | In uah |
| --- | --- |
| A Codex login (`codex login`) | uah uses the same ChatGPT login and refreshes it as Codex does; your plan's usage shows in the footer |
| `AGENTS.md` and `AGENTS.override.md` | Found the same way, from the project root down; `project_doc_fallback_filenames = ["CLAUDE.md"]` reads `CLAUDE.md` too |
| Skills in `.agents/skills` or `$CODEX_HOME/skills` | Offered as they are, beside `~/.uah/skills` |
| `[mcp_servers]` in Codex's `config.toml` | The same format; `uah mcp add` writes it |
| Codex's `.rules` files with `prefix_rule` | The same [command rules](internal/rules/README.md) |
| Claude Code's `.claude/agents/*.md` | Work as [agent files](docs/guide.md#33-subagents-and-agent-files), as do Codex's TOML role files |
| Claude Code hooks | The same contract: JSON on stdin, exit 2 blocks ([hooks](internal/hooks/README.md)) |
| `--dangerously-bypass-approvals-and-sandbox` | Accepted, as uah's `--yolo` |

uah keeps everything of its own in `~/.uah`, not `~/.codex`; the [configuration](#configuration) section has the files and their order.
<!-- /memoria:section -->

---

<!-- memoria:section id="context" files="cmd/uah/context.go cmd/uah/prompts.go internal/app/context.go internal/systemskills/skills/uah-customization/SKILL.md" -->
## Context preparation

Every new session, a subagent's included, starts with one message of facts the model would otherwise learn by failing: which shell runs its commands and which constructs break there (fish, zsh, macOS's bash 3.2, BSD flags), what the sandbox lets it write and where its private `$TMPDIR` is, the git branch and status, which AGENTS.md and CLAUDE.md files are already loaded, and how to size command output. In the agent benchmark, v1.8.0 took 13% less wall time and ran 39% fewer failed commands than v1.7.5, which had no such message.

On submit, resume or fork, uah appends corrections when the Git checkout, applied permissions or project instructions change. Earlier messages stay in place. The context preview and the session list only additional writable roots the sandbox accepts. Moving the session to another workspace retires the old directory rules. If the project or workspace directory is replaced while a run is live, a patch must wait until uah can verify the instructions again. A task naming `api/main.go` also gets the rules in `api/`. If a patch introduces a target with unseen rules, `apply_patch` returns them for review before writing.

The text comes from Markdown modules with front matter that says when each applies. Add your own in `~/.uah/prompts/context.d/`, share a project's in `.uah/context.d/`, or turn on a library module (`go`, `python-venv`, `node`, `rust`, `docker`, `git-lfs`) with `[context] modules = ["go"]`. `uah context` shows which modules apply in a workspace and why:

```console
$ uah context            # in a Go repository, in fish on macOS, with [context] modules = ["go"]
BLOCK        MODULE                   SOURCE   STATE  APPLIES  WHY
environment  environment/intro        builtin  on     yes      applies
environment  environment/bash         builtin  on     no       when.shell: fish is not bash
environment  environment/fish         builtin  on     yes      applies
environment  os/darwin                builtin  on     yes      applies
sandbox      sandbox/workspace-write  builtin  on     yes      applies
sandbox      sandbox/tmpdir           builtin  on     yes      applies
...
docker       library/docker           library  off    no       disabled (enabled: false; [context] modules can turn it on)
go           library/go               library  on     yes      applies
$ uah context --show     # the message a new session gets
```

The [context preparation guide](docs/context-preparation.md) explains the module format, where modules come from, the library, security, recipes, and troubleshooting. Ask the agent too: the built-in `uah-customization` skill describes the system.
<!-- /memoria:section -->

---

<!-- memoria:section id="configuration" files="internal/config/config.go internal/config/layers.go internal/config/merge.go cmd/uah/flags.go cmd/uah/config.go cmd/uah/configupdate.go internal/config/keys.go internal/config/transcript.go internal/config/newsettings.go internal/config/update.go internal/app/resolve.go internal/app/setup.go internal/app/catalog_defaults.go internal/app/defaultmodel.go internal/app/explain.go internal/app/explain_files.go internal/app/compaction.go internal/app/configedit.go internal/app/websearch.go internal/config/edit.go internal/config/legacy.go internal/home/home.go internal/home/migrate/migrate.go .uah/config.toml internal/toolpolicy/toolpolicy.go" -->
## Configuration

Everything uah reads and writes lives in `~/.uah`, as Codex keeps `~/.codex`: the configuration, command rules, `AGENTS.md`, agents, prompts, skills, hook trust, MCP credentials, sessions, run records, the session index, prompt history, pasted images, the model cache, and logs. `UAH_HOME` names another home; `--config` (`UAH_CONFIG`) and `--state-dir` (`UAH_STATE_DIR`) move just the user file or the state.

The TOML files, each merged over the ones before it:

| File | Applies to | When |
| --- | --- | --- |
| `~/.uah/config.toml` (or `--config`) | Every workspace | Always |
| `~/.uah/config.d/*.toml`, in lexical order | Every workspace | Always; for configuration another program owns, such as a terminal host's hooks |
| The file `UAH_EXTRA_CONFIG` names | Every workspace | When the variable is set, as for one session's MCP servers and permissions |
| `<workspace>/.uah/config.toml` | One workspace | The user file or a layer marks the workspace `trusted` under `[projects]`; its hooks also need `uah hooks trust` |

When no model is set for OpenAI or OpenAI Codex, uah checks the [default and fallbacks](internal/models/README.md#refresh-the-bundled-catalog) against the login’s model list. Without a list it uses the provider’s fallback.

A flag wins over the environment, which wins over a resumed session's settings (its provider, model, effort, fast mode, service tier, adaptive effort, and permission mode), then the project file, `UAH_EXTRA_CONFIG`, `config.d`, the user file, and the defaults. The tool policy is the exception: every file, the resumed session, and the flags can only narrow it ([tool policy](docs/configuration.md#4-tool-policy)). Unknown keys are errors, so a typo fails loudly.

Earlier versions used `~/.config/uagent`, `~/.local/state/unreal-agent`, and a project's `.uagent`. On its first start without `~/.uah`, uah copies the two folders into `~/.uah` and says so; the old folders are only read. It never moves a project's `.uagent`: uah and `uah doctor` show the `git mv .uagent .uah` that does. `UAGENT_CONFIG` and `UAGENT_STATE_DIR` are no longer read, and uah warns when either is set.

`/config` in the TUI changes the basic settings in the user file (see [the `/config` panel](docs/guide.md#15-config-and-uah-config)). Every key, by group. The [configuration reference](docs/configuration.md) gives each one's type, default, flag, and merge rule, and the environment variables.

| Group | Keys |
| --- | --- |
| Model | `provider`, `model`, `effort`, `fast`, `service_tier`, `adaptive_effort`, `model_verbosity`, `context_preparation`, `web_search`, `max_disk`, `max_wait`, `block_state_in_workspace`, `request_max_attempts`, `stream_idle_timeout_ms`, `responses_websocket`; `[context]` `modules`; `[features]` `ultrafast_mode` |
| Sandbox | `permission_mode`, `sandbox_mode`, `user_shell_sandbox`; `[sandbox_workspace_write]` `network_access`, `writable_roots`; `[shell_environment_policy]` `inherit`, `ignore_default_excludes`, `exclude`, `include_only`, `set` |
| Approvals | `approval_policy`, `approvals_reviewer`; `[approvals]` `allow`, `forbid`; `[review]` `model`, `effort`, `timeout`, `policy_file`, `guardian_markers` |
| Compaction | `auto_compact_percent`, `model_auto_compact_token_limit`, `model_context_window`, `compact_model`, `compact_effort`, `compact_prompt`, `experimental_compact_prompt_file`, `compact_user_message_max_tokens`, `compact_elide_after_calls`, `compact_keep_recent_calls`, `remote_compaction`. [Background preview](docs/guide.md#38-compaction-and-context) with `UAH_BACKGROUND_COMPACTION=on` |
| Instructions and skills | `model_instructions_file`, `project_doc_fallback_filenames`, `project_root_markers`, `project_doc_max_bytes`; `[instructions]` `enabled`, `max_bytes`; `[skills]` `enabled` |
| Tools | `[tools]` `allow`, `deny`; `[tools.experimental_request_user_input]` `enabled`; `[tools.bridge]` `enabled` |
| Hooks | `[[hooks.<Event>]]` `matcher`, `command`, `timeout` |
| MCP tool search | `[tool_search]` `defer_servers` selects existing servers by name. Off by default. |
| MCP servers | `[mcp_servers.<name>]` `command`, `args`, `env`, `env_vars`, `cwd`, `url`, `bearer_token_env_var`, `http_headers`, `env_http_headers`, `enabled`, `required`, `startup_timeout_sec`, `startup_timeout_ms`, `tool_timeout_sec`, `enabled_tools`, `disabled_tools`, `supports_parallel_tool_calls`, `default_tools_approval_mode`, `tools.<tool>.approval_mode`, `auth`, `scopes`, `oauth_resource`; `[mcp_servers.<name>.oauth]` `client_id`, `callback_url`, `callback_port`; `mcp_oauth_credentials_store`, `mcp_oauth_callback_port`, `mcp_oauth_callback_url` |
| Subagents | `[agents]` `enabled`, `max_concurrent_threads_per_session` (or Codex's older `max_threads`), `max_depth`, `default_subagent_model`, `default_subagent_reasoning_effort`; `[questions]` `subagents` |
| Goals | `[features]` `goals`; `[goals]` `max_goal_token_budget`, `max_continuations`, `turns_per_run` |
| Advisor | `[advisor]` `model`, `effort`, `command`, `input`, `max_input_tokens`, `timeout`, `max_uses`, `subagents` |
| `/review` | `review_model`, `review_time_limit`, `review_token_limit`, `review_command_timeout` |
| TUI | `[tui]` `details`, `mouse`, `title`, `program_status`, `file_links`, `sync_in_multiplexer`, `keep_blanks`, `skill_mentions` |
| [Compact transcript](docs/configuration.md#113-compact-transcript-transcript) | `[transcript]` `group_tool_calls`, `group_edits`, `group_advisor`, `group_agents`, `fold_runs`, `pin_prompt` |
| Prompt history | `[history]` `persistence`, `max_bytes` |
| Projects | `[projects."<path>"]` `trusted` |

A short user file:

```toml
model = "gpt-6-sol"
effort = "high"
sandbox_mode = "workspace-write"                 # read-only, workspace-write; no sandbox is --yolo
project_doc_fallback_filenames = ["CLAUDE.md"]   # also read CLAUDE.md

[approvals]
allow = ["go test", "git status"]

[mcp_servers.docs]
command = "npx"
args = ["-y", "@example/docs-mcp"]

[projects."/Users/me/code/proj"]
trusted = true   # apply this workspace's .uah/config.toml
```

After an update, the first TUI session names each setting the update added, once, and `uah config update` adds those your user file does not set as comments, with examples to uncomment ([new settings](docs/configuration.md#15-new-settings-after-an-update)).

This repository's own [.uah/config.toml](.uah/config.toml) is a working project file: its `[approvals] forbid` rules keep the agent from `rm -rf /`, force pushes, and `git reset --hard`.
<!-- /memoria:section -->

---

<!-- memoria:section id="development" files="AGENTS.md CONTRIBUTING.md .github/pull_request_template.md .github/ISSUE_TEMPLATE/bug.md .github/ISSUE_TEMPLATE/idea.md .github/workflows/pr-description.yml scripts/memoria-pin scripts/lint scripts/ci-wait scripts/release-check.sh .github/workflows/ci.yml .github/workflows/release.yml .github/workflows/agentbench.yml scripts/package-release.sh .golangci.yml cmd/uah/compaction.go cmd/uah/compactionprobe.go testing/fakellm/fakellm.go testing/harnesstest/harnesstest.go testing/harnesstest/runner.go testing/harnesstest/home.go testing/harnesstest/git.go" -->
## Development

See [Contributing](CONTRIBUTING.md) to report a bug, suggest an idea or open a pull request. Drafts are welcome. For a PR ready for review, fill in **Change** and **Checks** in the [template](.github/pull_request_template.md).

Start with the [agent index](AGENTS.md), [trace a turn through the modules](docs/architecture/README.md) or [make and verify a change](docs/agents/changes.md).

The runner and the uagent supervisor share one [uah-core](https://github.com/viktordanov/uah-core) dependency. The [runtime migration](docs/design/196-runtime/README.md) covers the package moves, local build and compatibility checks.

Tests need no model or tokens: the engine runs against `testing/fakellm`, a scripted Responses API, and session and TUI tests also run on the supervisor's fake runner (`uah-core/run/testing/fakerunner`) through `harnesstest.RunnerEngine`, a test-only engine. One test drives the real `uah-core-runner` and the embedded engine with the same script and requires the same events; `go test -short` skips it. Tests never read your `~/.uah` or `~/.codex`: each package that could runs through `harnesstest.IsolatedMain`, which gives it a temporary `UAH_HOME`, `HOME`, and `CODEX_HOME`. The runners and the test MCP server (`testing/mcpserver`) are built once per test binary into one temporary directory, which `harnesstest.Main`, called by `IsolatedMain`, removes when the tests end; a package that builds them calls one of the two from `TestMain`, or its tests fail. Tests that need real repositories make them with `harnesstest.Git`, which reads no user or system git configuration.

<!-- memoria:export id="development-commands" -->
```sh
go run ./cmd/uah --version   # build and run
go test -race ./...          # unit and end-to-end tests
go test -race -short ./...   # the same without the slow ones (backoff waits, built runners, the bench dry run)
scripts/lint                 # lint for Linux and macOS with CI's golangci-lint version
scripts/memoria-pin check    # check docs with the CI version of Memoria (Python 3)
```
<!-- /memoria:export -->

Start with the [release checklist](docs/releasing.md#release-checklist). Before building, [scripts/release-check.sh](scripts/release-check.sh) checks the local candidate and extracts the public notes with `--notes`. For a minor version, [refresh the title image](docs/releasing.md#write-the-notes-and-refresh-the-title) from [title.html](docs/assets/title.html).

Pushing a `v1.2.3` tag builds the release archives for macOS and Linux (arm64 and x86_64) with [scripts/package-release.sh](scripts/package-release.sh) and attaches them to the GitHub release, each with a `.sha256` file. Two builds of the same commit with the same Go version and the same tar give the same bytes. The script runs with GNU tar, as in CI, or with macOS's own tar. To rebuild an existing tag, run the Release assets workflow with the tag.

After the archives are published, follow [Release uah on Homebrew and AUR](docs/releasing-packages.md) to update both packages.

CI runs the race tests with `-short` and the Markdown renderer's benchmarks once (so they keep running; its tests hold the bounds) in one job, the tests that `-short` skips in a second job beside it, with the tests that skip under the race detector (the performance ceilings, the Markdown renderer's every-prefix tests) run without it, and the linter, on pull requests and on pushes to `main`; `go test` compiles every package, so there is no build step. The test job installs bubblewrap and fish, so the Linux sandbox's tests and the fish snapshot's run there; Ubuntu's fish 3.7 is older than the snapshot needs, so there they check that fish reads its configuration. The dedicated agentbench workflow validates all tasks, including slow fixtures, when `tools/agentbench` changes and nightly. It reuses compiled Go packages and reruns the checks. The linter fails on a function above 20 cyclomatic complexity, a backstop for the rule of about 15. Design records, the task guides, the architecture rules, and the documentation procedure are in [docs](docs/README.md):

<!-- memoria:import src="docs/README.md#summary" -->
The task guides cover using and configuring uah. The project model connects design decisions to package contracts, tests and measured results. The ledger on main records open work.
<!-- /memoria:import -->

[`bench/tui`](bench/tui/README.md) is a separate Go module with the benchmark behind first choosing Bubble Tea v2, which uah has since replaced with its own terminal layer ([TUI design](docs/design/tui.md#framework-revised-our-own-terminal-layer)). `go test -run '^$' -bench Markdown -benchmem ./internal/tui/render` measures the Markdown renderer. `uah compaction eval [session file or directory]`, a hidden command, compares the compaction strategies on recorded sessions and prints tables of numbers only; its tests hold the strategies to their bounds on a synthetic session ([internal/compaction](internal/compaction/README.md#measuring-compaction)). `uah compaction probe <plan.json>`, also hidden, asks a model questions after each compaction and has a judge score the answers, with real calls on the compaction lab's session copies; `--v1` checks offline that each probe sends the expected request ([probes](internal/compaction/README.md#probes-with-real-calls)).

[`tools`](tools/README.md) lists every harness that measures uah, with how to run each and where its results go. For performance changes, [compare the base and candidate](tools/perf/README.md#run-it) on the same workload.

<!-- memoria:import src="tools/README.md#summary" -->
Use the performance harness to measure local costs and the agent benchmark to compare answers on coding tasks. The maintenance guides cover changes to models, API bindings and packages.
<!-- /memoria:import -->

### Code map

Each part of uah is documented next to its code:

| README | Covers |
| --- | --- |
| [Sessions](internal/session/README.md) | A session's queue, its one live run, approvals, hooks, and goals |
| [Session index](internal/store/README.md) | The SQLite index behind `uah sessions` and search |
| [Session file](internal/sessionfile/README.md) | The runner's `sessions/<id>.session.jsonl` format |
| [TUI](internal/tui/README.md) | Keys, commands, rendering, and the terminal layer |
| [Engine](internal/engine/README.md) | uah-core run in process, and what varies by provider and model |
| [Patches](internal/patch/README.md) | `apply_patch`, its format, and its diffs |
| [Instructions](internal/instructions/README.md) | AGENTS.md discovery, the system prompt, and skills |
| [Context preparation](internal/contextprep/README.md) | Opening facts and later corrections |
| [Sandbox](internal/sandbox/README.md) | Seatbelt and bubblewrap profiles |
| [Approvals](internal/approval/README.md), [rules](internal/rules/README.md), [auto-review](internal/review/README.md) | Who decides that a command runs, and in what order |
| [Hooks](internal/hooks/README.md) | Every hook event and its payload |
| [MCP](internal/mcp/README.md) | MCP servers, their tools, resources, prompts, and OAuth |
| [Tool bridge](internal/toolbridge/README.md) | `uah tool`: how a command calls MCP tools or Computer Use |
| [Subagents](internal/agents/README.md) | The multi-agent tools, roles, limits, and resume |
| [Persistent mode](internal/persistent/README.md) | Model instructions and the time budget for a persistent session |
| [Goals](internal/goal/README.md) | `/goal`, its texts, and its guards |
| [Compaction](internal/compaction/README.md) | Compaction, the state ledger, and its evaluation |
| [Model catalog](internal/models/README.md) | Which models a login can use, and the model profiles: how each model family counts tokens and which history edits it accepts |
| [Plan usage](internal/usage/README.md) | The ChatGPT plan's rate limits |
<!-- /memoria:section -->

---

<!-- memoria:section id="credits" files="LICENSE NOTICE THIRD_PARTY_NOTICES.md" -->
## License and acknowledgements

uah is licensed under the [Apache License, Version 2.0](LICENSE).

uah owes its shape to [OpenAI Codex](https://github.com/openai/codex). Its configuration format, sandbox profiles, approval rules, auto-review, compaction, `apply_patch`, MCP handling, subagent tools, `/review`, and how tool calls are classified follow Codex closely, and some of its code and prompts are adapted from Codex's (Apache License 2.0, Copyright 2025 OpenAI), with the shell word splitting Codex uses adapted from [rust-shlex](https://github.com/comex/rust-shlex) (MIT or Apache License 2.0). [uah-core](https://github.com/viktordanov/uah-core) includes the [uagent](https://github.com/viktordanov/uagent) supervisor (Apache License 2.0). Its agent loop started from [unreal-agent](https://github.com/unreallabsai/unreal-agent) (MIT License, Copyright 2026 Unreal Labs) and has gone its own way since. A few uah files are adapted from unreal-agent. Uah also borrows ideas from [Claude Code](https://code.claude.com) (hooks, `/context`, Markdown agents, permission modes). [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) lists every adapted file and its license, and the one open-source project the agent benchmark carries as a task's repository ([smithy-go](https://github.com/aws/smithy-go), Apache License 2.0).
<!-- /memoria:section -->
