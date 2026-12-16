# Context preparation

Every new uah session starts with a short message about the shell, operating system, sandbox, private `$TMPDIR`, Git checkout, loaded instructions and Bash output. You can read, replace and extend the Markdown modules that supply its guidance. When the checkout, permissions or project instructions change, uah sends a correction with the next task.

This page is the user guide: what the message holds, how modules work and where they come from, and the commands, recipes, and fixes for changing them. The [implementation reference](../internal/contextprep/README.md) describes the code, and the [configuration reference](configuration.md#57-context-modules) lists the keys.

1. [The prepared message](#1-the-prepared-message)
   - [1.1 Why it exists](#11-why-it-exists)
   - [1.2 What the model receives](#12-what-the-model-receives)
   - [1.3 Blocks](#13-blocks)
2. [Modules](#2-modules)
   - [2.1 Modules and blocks](#21-modules-and-blocks)
   - [2.2 The module format](#22-the-module-format)
   - [2.3 The `when` keys](#23-the-when-keys)
   - [2.4 When a module applies](#24-when-a-module-applies)
   - [2.5 Placeholders](#25-placeholders)
3. [Module sources](#3-module-sources)
   - [3.1 Where modules come from](#31-where-modules-come-from)
   - [3.2 Overrides and updates](#32-overrides-and-updates)
   - [3.3 The library](#33-the-library)
4. [Commands](#4-commands)
5. [Recipes](#5-recipes)
   - [5.1 Add your own module](#51-add-your-own-module)
   - [5.2 Enable a library module](#52-enable-a-library-module)
   - [5.3 Add a library-style module of your own](#53-add-a-library-style-module-of-your-own)
   - [5.4 Change one built-in module](#54-change-one-built-in-module)
   - [5.5 Share a module with a project's team](#55-share-a-module-with-a-projects-team)
6. [Security](#6-security)
   - [6.1 Checks](#61-checks)
   - [6.2 Project module trust](#62-project-module-trust)
7. [Troubleshooting](#7-troubleshooting)
   - [7.1 The WHY column](#71-the-why-column)
   - [7.2 Other problems](#72-other-problems)

---

## 1. The prepared message

What the developer message is for, when a session gets it, and the blocks it is made of.

### 1.1 Why it exists

Without it, a model writes POSIX `sh` in fish, uses GNU flags on macOS, writes into a read-only sandbox, searches the disk for AGENTS.md files that are already in its prompt, and reruns commands whose output was cut. Each mistake costs a failed command and a turn.

- **Benchmark:** in the agent benchmark, v1.8.0 with context preparation took 13% less wall time and had 39% fewer failed commands than v1.7.5 without it.
- **First measurements:** the first round is in the [ledger](ledger/LEDGER.md#done) (item 108): fish syntax errors fell from 22 to 0, heredoc failures from 25 to 0, and AGENTS.md searches from 45 to 0.

<sub>[↑ Back to top](#context-preparation)</sub>

### 1.2 What the model receives

When a new session starts, uah sends one developer message before the first user message. The model reads a developer message as the harness's, not the user's.

```text
<context_preparation>
uah prepared this when the session started, so you need not look it up again. It describes the session as it began; files and git's state may change as you work.

## environment
Commands run in fish (/opt/homebrew/bin/fish -c) on macOS.
...

## sandbox
...

## workspace
...

## agent files
...

## harness
...

## go
Go: when the build cache cannot be written in the sandbox, ...
</context_preparation>
```

- **Starting a session.** The main agent and each new subagent get an opening snapshot. Resumed sessions and forks reuse the snapshot in their history.
- **Changes.** On each submit, including the first after a resume or fork, uah checks the working directory, Git worktree, branch or detached revision, applied permissions and project instructions. Only changed facts get `<context_update>` messages. A fork also gets its own `$TMPDIR` when its history names the parent’s. Persistent mode renews its deadline separately.
- **History.** With preparation enabled, a clear rebuilds the snapshot during a live run or before the next task when idle. A request still being prepared when you clear uses the fresh snapshot, even if uah has already built its original history. If a pending task survives the clear and its directory rules cannot be read, uah keeps the last verified copy with a warning until it can check again. Tasks submitted with preparation off stay in the conversation. Re-enabling preparation never uses those tasks to look up new instruction files. Clearing with preparation off discards the old snapshot and corrections. Reopening with preparation enabled then builds a fresh snapshot. A rewind removes the directory rules introduced by the abandoned task and restores the facts in the remaining history. Compaction keeps the latest corrections. The Git status and file listing describe the opening checkout and can go out of date.
- **Prompt cache.** Updates follow the existing messages. They leave the system prompt and earlier messages in place.
- **Turning it off.** Set `context_preparation = false`, pass `--no-context-preparation`, or set `UAH_CONTEXT_PREPARATION=off`. This also turns off the path checks below.

Notifications, review handoffs and records from `!` shell commands can contain file names. They do not select directories, load skills or extend the wait for an optional MCP server. For MCP prompts, selection stops at the first embedded resource or resource link. A later message you write can still name the same file. Older sessions without recorded message origins keep their earlier behavior.

When a task names `api/main.go`, uah checks `api` for a more specific instruction file before sending the task. It checks up to 32 distinct path mentions per message and their ancestors in the workspace. A task or patch checks up to 128 directories. Absolute paths can use the name you opened the workspace under. Only protected names below the workspace limit this lookup. If an instruction file cannot be read, uah reports the problem and still supplies the rules for other paths. When you continue, uah can find a new instruction file even in a directory that had none. It checks up to 128 directories along recent task paths and above known rules, plus up to 128 known rule directories themselves. Each lookup shares the configured text limit up to 32 KiB. When an included file is too large, the notice names the included file. A protected directory ends discovery at its parent, whose rules still apply. An `AGENTS.override.md` takes precedence over `AGENTS.md`, followed by any configured fallback names. Closer directories take precedence. User instructions outside the project come from the host prompt loaded at startup.

A project instruction file can link directly to a visible regular file within the project. For a rule below the workspace, the target must stay inside the workspace. During a refresh, each `@` include must name a regular file reached without links. A leading `./` or `../` is fine within the same root. Use `@policy.md` directly instead of `@missing/../policy.md` or `@policy.md/`. If a link or include fails verification, uah warns the model, keeps the last verified rule and stops patches that need it.

`apply_patch` checks both ends of a move and every other target. If the model has yet to see an applicable rule, the call returns that rule without writing anything. A new call is required. Large notices may need several calls because each result carries only complete rules that fit the tool output limit. A patch that would recreate a missing directory first reports any rules that disappeared with it. The next task rechecks the rules shown in a patch notice and looks for new parent rules, including after a resume. If a rule becomes unreadable, uah warns the model and preserves its last verified text through compaction. Revisiting a directory that has disappeared withdraws its earlier rules, even after they leave the active set. A rule change while approval is pending also stops the write, even beyond the displayed text. uah verifies up to 8 MiB of source files per lookup and stops the patch if the files exceed that limit. Normal approvals and sandbox limits still apply. Shell commands do not go through this patch check.

`--no-instructions` and `[instructions] enabled = false` disable instruction discovery. A replacement system prompt such as the reviewer’s also keeps project rules out. If a resumed session previously used project rules, uah adds one message withdrawing them. The original conversation still contains the earlier text. Compaction drops the old rule updates and keeps the withdrawal. This also works when you turn context preparation off at the same time. After you re-enable instructions, uah ignores paths mentioned only while discovery was off. Mentioning a path again or patching it triggers the normal checks.

<sub>[↑ Back to top](#context-preparation)</sub>

### 1.3 Blocks

The blocks come in this order:

| Block | What it says | From |
| --- | --- | --- |
| `environment` | The shell and the OS, and the constructs that break in a shell that is not POSIX, zsh's gotchas, macOS's bash 3.2, and BSD flags. When uah was started without the user's environment, also which shell uah picked as `$SHELL` was unset, that the locale is not UTF-8, and which of the user's tool directories `PATH` lacks | Modules `environment/*`, `os/*` |
| `sandbox` | What sandboxed commands may write, the session's private `$TMPDIR`, and what macOS's sandbox blocks | Modules `sandbox/*` |
| `workspace` | The git branch, `git status --short`, and the tracked files by top directory | Code (git's output), not modules |
| `agent files` | Which workspace instructions the host prompt includes, omits or disables. Subdirectories can have additional rules | Modules `agent-files*` |
| `harness` | How to size the Bash tool's `max_output_length`, and, where commands can call the session's MCP tools, how to script them with `uah tool` | Modules `harness/output`, `harness/tool-bridge` |
| One block per extra module | Each library, user, or project module that applies, titled with its id | The module |

- **Empty blocks:** a block with nothing to say is left out.
- **Size limits:** each block is cut at 4 KiB and the whole message at 16 KiB; a cut ends at a line break with `(cut: the rest is over N bytes)`.

<sub>[↑ Back to top](#context-preparation)</sub>

---

## 2. Modules

How a module is written, which sessions it applies to, and the placeholders its text can use.

### 2.1 Modules and blocks

Every text in the message, except the `workspace` block, comes from a module: a Markdown file whose front matter says when it applies.

- **Built-in blocks:** a built-in block joins the text of its modules that apply, one line apart, in a fixed order.
- **Extra blocks:** every other module that applies is a block of its own.
- **Inspecting them:** `uah context` lists every module and whether it applies here. `uah prompts show context/<path>` prints a built-in, such as `context/environment/fish`. See [Commands](#4-commands).

<sub>[↑ Back to top](#context-preparation)</sub>

### 2.2 The module format

A module is front matter between two `---` lines, then the text:

```markdown
---
id: my-go
description: Our Go conventions, for repositories with a go.mod
when: {os: [darwin, linux], agent: [main]}
files: [go.mod]
check: [go, version]
enabled: false
---
Run mage test instead of go test; CI runs the same target. Put caches in {{tmpdir}}.
```

| Key | Required | Value |
| --- | --- | --- |
| `id` | Yes | The file's name without `.md`. Lower-case letters, digits, `-`, and `_`, starting with a letter or digit, at most 40 characters |
| `description` | Yes | 1 to 200 characters. `uah context` shows it |
| `when` | No | The session facts the module needs; see [The `when` keys](#23-the-when-keys) and [When a module applies](#24-when-a-module-applies). Absent: any session |
| `files` | No | Workspace paths, one of which must exist. Relative, inside the workspace (no `..`, not absolute); `*` is the only pattern and matches within one path element, such as `cmd/*/main.go` |
| `check` | No | A command as an argv list, such as `[go, version]`, that must exit 0. See [Checks](#61-checks) |
| `enabled` | No | `false` keeps the module off until `[context] modules` names its id. True by default. For a built-in block's module, `false` turns it off and the configuration cannot turn it on |

- **The text:** the text after the front matter may be Markdown. It is data: uah inserts the [placeholders](#25-placeholders) and sends it, and never runs it.
- **Strict schema:** an unknown key, a value of the wrong type, an unknown `when` value, or an unknown placeholder is an error: `uah context` lists the file with the error, and the module never applies.
- **Limits:** a file is at most 16 KiB, its front matter at most 2 KiB, a list at most 16 values, and a check word at most 256 bytes. uah reads at most 64 files from a folder.

<sub>[↑ Back to top](#context-preparation)</sub>

### 2.3 The `when` keys

`when` names the session facts a module needs; each key is a list of accepted values or a bool.

| Key | Type | Values |
| --- | --- | --- |
| `shell` | list | The shell's family, from its base name: `bash`, `zsh`, `sh`, `fish`, `nu`, `xonsh`, `elvish`, `pwsh`, `cmd`, `csh`, `other` |
| `shell_path` | list | The shell's exact absolute path, such as `/bin/bash` |
| `os` | list | Go's name for the OS: `darwin`, `linux`, `freebsd`, `windows`, and so on |
| `sandbox` | list | The sandbox mode at session start: `read-only`, `workspace-write`, or `none` (yolo, or no sandbox on the system) |
| `agent` | list | `main` or `subagent` |
| `network` | bool | Whether sandboxed commands have network access |
| `instructions` | bool | Whether any instruction files (AGENTS.md and so on) were loaded into the system prompt |
| `instructions_omitted` | bool | Whether the system prompt leaves the workspace's instruction files out on purpose, as the system prompt of `/review`'s reviewer does, which replaces uah's |
| `instructions_off` | bool | Whether loading instruction files is turned off (`--no-instructions`, or `instructions.enabled = false`); then none is looked for, so `instructions` and `instructions_omitted` are false whether or not the workspace has any |
| `shell_source` | list | Where the shell came from: `env` (`$SHELL`, a bare name looked up on `PATH`), `login` (the login shell from the user database, as `$SHELL` was unset or not an executable file), or `default` (`/bin/sh`, as neither was usable) |
| `utf8` | bool | Whether the locale commands get names UTF-8: `LC_ALL`, else `LC_CTYPE`, else `LANG`, the first that is set, after `[shell_environment_policy]` |
| `path_minimal` | bool | Whether the `PATH` commands get has none of the user's tool directories that exist: `/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin`, `~/go/bin`, `~/.cargo/bin` |
| `tool_bridge` | bool | Whether the session's commands can call MCP tools or Computer Use with `uah tool` (the [tool bridge](guide.md#310-scripted-tool-calls) is on, the session offers Bash and has MCP servers or Computer Use) |

<sub>[↑ Back to top](#context-preparation)</sub>

### 2.4 When a module applies

A module applies only when every key that is present matches: `when`, `files`, and `check` are combined with AND, and so are the keys inside `when`.

- **Lists:** inside one list, one value is enough: `shell: [fish, nu]` matches fish or nushell (OR). The same holds for `files`: one path must exist.
- **Absent keys:** an absent key, or an empty list, matches every session.

uah evaluates a module in this order and stops at the first step that fails:

1. The file parses.
2. The module is enabled.
3. It is trusted (a project's module only).
4. `when` matches.
5. One of the `files` exists in the workspace.
6. Each placeholder in the text has a value in this session.
7. The `check` exits 0.

- **Cost.** Cheap checks run first. Within a preparation pass, modules that use the same command share its result.
- **Timing.** The full set runs at startup and when rebuilding after a clear. Adding or losing a writable directory grant during a workspace-write run updates the guidance on the next model request, even if the mode stays the same. A permission change can reevaluate the sandbox modules. Successive tool results reuse the same correction until the mode or applicable writable grants change, a clear rebuilds the snapshot or a submit records new guidance.

<sub>[↑ Back to top](#context-preparation)</sub>

### 2.5 Placeholders

The text may use these placeholders. Each is replaced with the session's value as plain text, in one pass, so a value that looks like a placeholder stays as it is.

| Placeholder | Value |
| --- | --- |
| `{{shell}}` | The shell's path, such as `/bin/zsh` |
| `{{shell_name}}` | The shell's family as the text names it, such as `zsh` |
| `{{os}}` | The OS's name: macOS, Linux, FreeBSD, Windows, and so on |
| `{{goos}}` | Go's name for the OS, such as `darwin` |
| `{{mode}}` | The sandbox mode, or `none` |
| `{{tmpdir}}` | The session's private temporary directory; none without a sandbox |
| `{{workspace}}` | The workspace's path |
| `{{agent}}` | `main` or `subagent` |
| `{{instruction_files}}` | The loaded instruction files as a `- ` list; none when none were loaded |
| `{{omitted_instruction_files}}` | The instruction files the system prompt leaves out on purpose, as a `- ` list; none when it leaves none out |
| `{{max_output_length}}` | The Bash tool's default output cap |
| `{{locale}}` | The variable that sets the character set and its value, such as `LANG=C`, or `LC_ALL, LC_CTYPE, and LANG unset` when none is set |
| `{{missing_path_dirs}}` | The user's tool directories that exist but `PATH` lacks, comma-separated; none when `PATH` has one of them |

- **No value:** a module whose placeholder has no value in the session does not apply. For example, a module that uses `{{tmpdir}}` does not apply in yolo mode.
- **Syntax:** every `{{` in the text must start one of these placeholders.

<sub>[↑ Back to top](#context-preparation)</sub>

---

## 3. Module sources

The five places modules come from, how an override replaces a built-in, and the library of modules that ship turned off.

### 3.1 Where modules come from

Modules come from uah itself, from your `~/.uah/prompts` folder, and from the workspace:

| Source | Where | How it is used |
| --- | --- | --- |
| Built-in | Embedded in uah, at paths such as `environment/fish` and `sandbox/tmpdir` | In its block |
| Your override | `~/.uah/prompts/context/<path>.md` | In place of the built-in of the same path, for as long as the file exists |
| Library | Embedded in uah, at `library/<id>` | As a block of its own, once `[context] modules` names its id |
| Your modules | `~/.uah/prompts/context.d/<id>.md` | As a block of its own |
| Project modules | `<workspace>/.uah/context.d/<id>.md` | As a block of its own, once `uah context trust` approves the file as it is |

- **`~/.uah`** is `$UAH_HOME` when that is set; the prompts folder is next to the user configuration file.
- **Order:** extra blocks follow the built-in blocks: the library's first, then yours, then the project's, each folder in file-name order.
- **Ids:** an extra module's id must be unused by the library and by the extras read before it. A second module with an id that is taken is listed with an error and does not apply. Give your own modules a prefix, such as `my-` or your team's name, so that a library module added in a later version cannot take the id.
- **Trust:** project modules apply only once trusted; see [Project module trust](#62-project-module-trust).

<sub>[↑ Back to top](#context-preparation)</sub>

### 3.2 Overrides and updates

An override replaces the built-in module completely, for as long as the file exists. When a later version of uah improves that module, the improvement does not reach you. Override only the modules you change, and delete an override when you no longer need it.

> [!WARNING]
> A file under `~/.uah/prompts/context/` pins its module: uah updates to that module stop reaching you. `uah prompts status` lists your overrides and flags copies that are identical to the built-in, and `uah prompts prune` deletes those copies.

- **Reference copies:** `uah prompts init` does not create overrides. It writes every built-in module to `~/.uah/prompts/context.defaults/`, a reference folder that uah never reads. Each run of `uah prompts init` rewrites the reference copies with the running version's text.
- **Making an override:** to change a module, copy its file from there to the same relative path under `~/.uah/prompts/context/` and edit the copy; see [Change one built-in module](#54-change-one-built-in-module).
- **Broken overrides:** an override that does not parse, or whose path names no built-in, is listed with its error by `uah context` and `uah prompts status`, and the built-in stays in use.
- **Library modules:** an override may also replace a library module (`library/<id>`).

<sub>[↑ Back to top](#context-preparation)</sub>

### 3.3 The library

The library ships with uah, turned off. Each library module has `enabled: false`, a `files` condition, and a `check`, so it applies only where you turn it on, the project has the files, and the tool is installed.

| Id | What it tells the model | Files (one must exist) | Check | Turn it on |
| --- | --- | --- | --- | --- |
| `go` | Set `GOCACHE` and `GOTMPDIR` under `$TMPDIR` when the build cache cannot be written; run one test with `-run '^TestName$'`; run `go vet ./...` before finishing | `go.mod`, `go.work` | `go version` | `[context] modules = ["go"]` |
| `python-venv` | Use the project's virtualenv, never `pip install` into the system, and point pip's cache at `$TMPDIR` | `pyproject.toml`, `requirements.txt`, `setup.py` | `python3 --version` | `[context] modules = ["python-venv"]` |
| `node` | Use the package manager the lockfile names, set `npm_config_cache` under `$TMPDIR`, and run one test file | `package.json` | `node --version` | `[context] modules = ["node"]` |
| `rust` | Use `cargo check` before `cargo build`, filter tests by name, and set `CARGO_HOME` under `$TMPDIR` when needed | `Cargo.toml` | `cargo --version` | `[context] modules = ["rust"]` |
| `docker` | The daemon's socket counts as network in the sandbox, so ask for escalation from the first try; use `docker compose` | `Dockerfile`, `compose.yaml`, `compose.yml`, `docker-compose.yml`, `docker-compose.yaml` | `docker --version` | `[context] modules = ["docker"]` |
| `git-lfs` | LFS files may be pointer files; `git lfs ls-files` lists them, and `git lfs pull` needs escalation for the network | `.gitattributes` | `git lfs version` | `[context] modules = ["git-lfs"]` |

- **Several at once:** `[context] modules` takes a list, so `modules = ["go", "docker"]` turns on both.
- **Where to set it:** in the user file for every workspace, or in a trusted project's `.uah/config.toml` for one.
- **Full text:** `uah prompts show context/library/<id>` prints a module's full text.
- **New versions:** new versions of uah can add library modules; they reach you because nothing on disk overrides them.

<sub>[↑ Back to top](#context-preparation)</sub>

---

## 4. Commands

`uah context` shows which modules apply and why; `uah prompts` prints, copies, and prunes the built-in modules.

| Command | Does |
| --- | --- |
| `uah context` | Lists every module: its block, path, source, state (`on`, `off`, `untrusted`, `error`), whether it applies to a new main session in this workspace, and why. Checks run as a session would run them |
| `uah context --show` | Also prints the prepared context of a new main session and of a read-only subagent |
| `uah context --json` | Prints the list as JSON; with `--show`, the two contexts too |
| `uah context trust` | Trusts the workspace's project modules as they are now |
| `uah prompts show context/<path>` | Prints a built-in module as uah ships it |
| `uah prompts init` | Writes the prompt files to `~/.uah/prompts` and the built-in modules to `~/.uah/prompts/context.defaults/` as a reference |
| `uah prompts status` | Lists your prompt files, your overrides (each marked edited, identical to the built-in, or not used because of an error), and your own modules |
| `uah prompts prune` | Deletes the overrides that are identical to the built-in; `--dry-run` only lists them |

A row of `uah context`:

```text
BLOCK        MODULE            SOURCE                                   STATE  APPLIES  WHY
environment  environment/fish  builtin                                  on     no       when.shell: zsh is not fish
go           library/go        library                                  on     yes      applies
my-go        context.d/my-go   user ~/.uah/prompts/context.d/my-go.md   off    no       disabled (enabled: false; [context] modules can turn it on)
```

- **Session flags:** `uah context` takes the same flags as a session, such as `--workspace`, `--sandbox`, and `--config`, so it shows what a session with those settings would get.
- **The WHY column:** it gives the first condition that failed; [The WHY column](#71-the-why-column) lists each reason and its fix.

<sub>[↑ Back to top](#context-preparation)</sub>

---

## 5. Recipes

Step-by-step changes: a module of your own, a library module, a built-in override, and a module shared through the repository.

### 5.1 Add your own module

1. Write `~/.uah/prompts/context.d/my-notes.md`:

   ```markdown
   ---
   id: my-notes
   description: How I like commits and tests
   when: {agent: [main]}
   ---
   Commit with a one-line subject in the imperative. Run the narrowest test that covers a change first.
   ```

2. Run `uah context` in a workspace and find the `my-notes` row. Its WHY column says `applies`, or the reason it does not.
3. Run `uah context --show` to read the message a new session gets.

<sub>[↑ Back to top](#context-preparation)</sub>

### 5.2 Enable a library module

1. Add to `~/.uah/config.toml`:

   ```toml
   [context]
   modules = ["go"]
   ```

2. Run `uah context` in a Go repository. The `library/go` row applies once `go.mod` or `go.work` exists and `go version` runs.

<sub>[↑ Back to top](#context-preparation)</sub>

### 5.3 Add a library-style module of your own

A module with `enabled: false` in your `context.d` behaves like a library module: it applies only where `[context] modules` names it. Use this for notes that suit some setups only.

1. Write `~/.uah/prompts/context.d/my-bazel.md`:

   ```markdown
   ---
   id: my-bazel
   description: Bazel, its cache in the sandbox and running one target
   files: [MODULE.bazel, WORKSPACE]
   check: [bazel, --version]
   enabled: false
   ---
   Bazel: pass --disk_cache=$TMPDIR/bazel when the cache cannot be written, and build one target, not //...
   ```

2. Turn it on where you want it: `[context] modules = ["my-bazel"]` in the user file, or in a trusted project's `.uah/config.toml` for that project only.

Your module adds to the library and replaces nothing, so uah updates still reach every built-in.

<sub>[↑ Back to top](#context-preparation)</sub>

### 5.4 Change one built-in module

1. Run `uah prompts init` once, or print the module with `uah prompts show context/environment/fish`.
2. Copy it to the same path under `context`:

   ```sh
   mkdir -p ~/.uah/prompts/context/environment
   cp ~/.uah/prompts/context.defaults/environment/fish.md ~/.uah/prompts/context/environment/fish.md
   ```

3. Edit the copy. Keep its `id`. `uah context` shows the row with `user (replaces the built-in)`.
4. To go back to the built-in, delete the file.

To turn a built-in module off, override it with `enabled: false`. An override pins the module; see [Overrides and updates](#32-overrides-and-updates).

<sub>[↑ Back to top](#context-preparation)</sub>

### 5.5 Share a module with a project's team

1. Commit `<repository>/.uah/context.d/repo-tests.md`:

   ```markdown
   ---
   id: repo-tests
   description: How this repository runs its tests
   files: [Makefile]
   ---
   Run make test-unit for a quick check; make test runs the integration suite and needs Docker.
   ```

2. Each teammate runs `uah context` in the repository (the row is `untrusted`), reads the file, and runs `uah context trust`.
3. After each change to the file, each teammate trusts it again.

<sub>[↑ Back to top](#context-preparation)</sub>

---

## 6. Security

Modules are text, and uah never runs a module's text. Only a module's `check` runs, and only a trusted project's modules are used.

### 6.1 Checks

A module's `check` is the only part of a module that runs, and it runs with these limits:

- **No shell:** `argv[0]` must be a name that uah finds on `PATH`, or an absolute path; a relative path with a `/` is an error. The other words are passed as they are, so `;`, `|`, and `$(...)` are plain characters.
- **Sandbox:** it runs in a sandbox: read-only, with no network, in the workspace. Where the system has no sandbox, checks do not run, and a module with a check does not apply.
- **Environment and time:** its environment is only `PATH` and `HOME`. It has no stdin, its output is discarded, and it is killed after 2 seconds.
- **When it runs:** it runs only when every earlier condition matched, and at most once per preparation pass for the same command. A clear or a change to the sandbox can trigger another pass.

<sub>[↑ Back to top](#context-preparation)</sub>

### 6.2 Project module trust

A project's modules come from the repository, so uah treats them like a project's hooks. A project module is listed but not used, and its check never runs, until you run `uah context trust` in the workspace.

- **Record:** trust is recorded in `~/.uah/trusted-hooks.json`, keyed by the workspace, the module's path, and the SHA-256 of its content.
- **Changes:** when the file changes, it is untrusted again until you trust it again.
- **Your own modules** in `~/.uah/prompts` need no trust: they are yours.

<sub>[↑ Back to top](#context-preparation)</sub>

---

## 7. Troubleshooting

`uah context` answers most questions: its WHY column gives the first condition that failed.

### 7.1 The WHY column

Each reason in the WHY column of `uah context` names the failed condition and points to its fix:

| WHY says | Meaning and fix |
| --- | --- |
| `disabled (enabled: false; ...)` | Add the id to `[context] modules`. A built-in block's module that you set to `enabled: false` stays off |
| `untrusted project module: ...` | Run `uah context trust` in the workspace, after reading the file |
| `when.<key>: ... is not ...` | The session does not match `when`. Check `--sandbox`, `$SHELL`, and the OS |
| `files: none of ... in the workspace` | None of the paths exists. Paths are relative to the workspace root |
| `{{name}} has no value in this session` | For example, `{{tmpdir}}` without a sandbox. Remove the placeholder or add `when: {sandbox: [read-only, workspace-write]}` |
| `check [...] failed: ...` | The command is not on `PATH`, exited non-zero, needed the network or a write, or took over 2 seconds. Without a sandbox, checks do not run at all |
| `error: ...` | The file does not parse, its id is not its file name, or its id is taken. The message names the problem |

<sub>[↑ Back to top](#context-preparation)</sub>

### 7.2 Other problems

Problems that `uah context` does not name, and how to fix each:

- **A module change does not show in the running session.** Start a new session to see the full set of modules. Resuming keeps the original snapshot and supplies corrections.
- **A uah update's new text does not show:** an override pins that module. Run `uah prompts status`, and `uah prompts prune` for identical copies; delete an edited override if you no longer need it.
- **A block ends with `(cut: ...)`:** the block is over 4 KiB or the message is over 16 KiB. Shorten the module, or split it with narrower `when` and `files` conditions.
- **Comparing sessions:** to compare sessions with and without the message, use `--no-context-preparation`.
- **Asking the agent:** the agent can answer questions about this system too: uah ships a built-in skill, `uah-customization`, that describes the module format and points the model to these commands.

<sub>[↑ Back to top](#context-preparation)</sub>
