<!-- memoria:section id="overview" files="contract.go prepare.go catalog.go" -->
# Context preparation

Context preparation gives a new session the facts its first turns would otherwise spend tool calls on. At the start of the session, adapters each write a short block about one part of the session: the environment, the sandbox, the workspace, the agent files, and the harness. The blocks' text is data: Markdown modules whose front matter says when each applies, which a user can replace and add to ([Modules](#modules)). uah sends the joined blocks once, as a developer message before the first user message. The model reads a developer message as the harness's, not the user's, so the block is no user turn and no request of its own: it goes with the first user message.

<!-- memoria:export id="summary" -->
Every new main session or subagent gets a developer message about its Git checkout, instruction files, shell, OS, sandbox, private `$TMPDIR` and Bash output. Markdown modules supply the guidance. A file under `~/.uah/prompts/context/` replaces a built-in module, and `~/.uah/prompts/context.d/` and trusted project files under `.uah/context.d/` add modules. `uah context` shows which apply and why. At submit, resume and fork, uah appends only changed checkout, permission and instruction facts. A fork also corrects the parent's `$TMPDIR`. Explicit task paths and patch targets can bring in more specific rules from workspace subdirectories. Turn off preparation with `context_preparation = false`, `--no-context-preparation`, or `UAH_CONTEXT_PREPARATION=off`.
<!-- /memoria:export -->

1. [The contract](#the-contract)
2. [The prepared block](#the-prepared-block)
3. [The adapters](#the-adapters)
4. [Modules](#modules)
5. [Tests](#tests)

The engine calls `Prepare` in `internal/engine/embedded/prepare.go`; the [engine README](../engine/README.md#context-preparation) describes when. This README is the implementation reference; the [user guide](../../docs/context-preparation.md) explains the feature to users, with recipes and troubleshooting.
<!-- /memoria:section -->

<!-- memoria:section id="contract" files="contract.go" -->
## The contract

`contract.go` holds the shared contract. Each adapter implements `Adapter`: `Name()` is the block's title, and `Prepare(ctx, Facts)` returns the block, or `""` when the adapter has nothing to say. `Facts` is what the engine knows when a session starts:

| Field | Value |
| --- | --- |
| `Workspace` | The session's working directory |
| `Checkout` | The working directory, Git worktree, Git directory and branch or detached revision used for change detection. When omitted, the workspace adapter obtains it |
| `InstructionFiles` | The instruction files in the system prompt, in order, as `internal/app` loaded them (`embedded.Config.InstructionFiles`) |
| `Shell` | The shell commands run in: `$SHELL` when it names an executable file, else the login shell from the user database, else `/bin/sh` |
| `ShellSource` | Where `Shell` came from: `env` (or `""`), `login`, or `default` |
| `Locale` | The variable that decides the character set and its value, such as `LANG=C`: `LC_ALL`, else `LC_CTYPE`, else `LANG`; `""` when none is set |
| `NotUTF8` | True when the locale does not name UTF-8 |
| `MissingPathDirs` | The user's tool directories that exist (`/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin`, `~/go/bin`, `~/.cargo/bin`) when `PATH` has none of them; empty otherwise |
| `GOOS` | The operating system, as `runtime.GOOS` names it |
| `Sandbox` | The sandbox mode of the permission mode when the session starts (`read-only`, `workspace-write`, or `""` with no sandbox, also when the system has none), its network access, and the session's private temporary directory |
| `Subagent` | True in a subagent's session |
| `MaxOutputLength` | The Bash tool's default `max_output_length`, which the engine passes from uah-core (40,000), or 0 when it is not known |

The zero value of each environment field is the normal case, so facts that leave them out get no line about them. `Facts.WithEnvironment(getenv, commands)` fills `Shell` and the four fields after it through `internal/shellenv`, a leaf: the shell from uah's environment, and the locale and `PATH` from the environment commands get, which the caller reads through the environment policy (`sandbox.EnvPolicy.Getenv`), so a `[shell_environment_policy]` that sets `LC_ALL` or `PATH` is what the notes describe. The engine and `uah context` both call it.

The text must be stable for the session: an adapter reads only the facts and the files, never the clock.

The package is a domain package ([architecture](../../docs/documentation/architecture.md#import-directions), rule 2): it imports no uah package but the leaf `internal/shellenv`, and nothing of the runtime. The engine (`internal/engine/embedded/prepare.go`) fills `Facts`, including what only the runtime knows, such as `MaxOutputLength`, and gives the modules a `Checker` that runs checks in its sandbox. No adapter parses another package's text: the instruction files come as paths, not from the system prompt's headers. `Workspace` runs read-only git through `os/exec`, as the domain package `internal/gitdiff` does.
<!-- /memoria:section -->

<!-- memoria:section id="block" files="prepare.go updates.go" -->
## The prepared block

`Prepare(ctx, facts, adapters...)` runs the adapters at the same time and joins their blocks in the adapters' order:

```text
<context_preparation>
uah prepared this when the session started, so you need not look it up again. It describes the session as it began; files and git's state may change as you work.

## environment
Commands run in zsh (/bin/zsh -c) on macOS.
...

## sandbox
...

## workspace
...

## agent files
...

## harness
...
</context_preparation>
```

An adapter with nothing to say gets no section. Each block is cut to 4 KiB (`MaxAdapterBytes`), or to the adapter's own cap when it implements `Limited`. Startup and later sandbox guidance share one 4 KiB allowance for text and writable roots. If the quoted paths cannot all fit, an omission notice replaces the list so a partial path cannot imply a different grant. The whole message is cut to 16 KiB (`MaxBytes`). A cut ends at a line break with `(cut: the rest is over N bytes)`. When no adapter has anything to say, the engine saves `Empty` as a baseline in the session log. Model requests, summaries and transcript views omit this marker. It keeps earlier rules from resurfacing after a clear.

`Update` marks a correction with `<context_update>` and a topic. `Recent` retains the newest correction per topic during replay and compaction. Path rules have one topic per directory and share a 64 KiB retention budget across at most 128 directories. When older rules fall out of that set, `Add` returns their topics. Live runs drop the content fingerprints of evicted rules and check them again on the next explicit path or patch. A directory digest survives eviction so a later lookup can withdraw rules that disappeared while the earlier text was still visible. A separate project check topic keeps a failed read from superseding the last valid workspace rules. `WithdrawRules` clears retained directory updates and both instruction checks when a resumed session opts out. Workspace and permission corrections stay. `NewRecent` restores whether the opening snapshot omitted instructions. `Recent.Omitted` tracks whether discovery has resumed independently of the workspace digest. A failed workspace check can be the first evidence of re-enabling, followed by readable nested rules. `AfterDrop` marks the first input after the latest eviction or instruction-policy change so a continuation skips discarded rules and paths mentioned only while discovery was off. `CurrentCheckout` uses one read-only Git command on an ordinary branch. It starts none when neither the workspace nor a folder above it has a `.git` or `HEAD` entry and `GIT_DIR` is unset. If a worktree or Git directory contains a newline, a separate read of the root identifies the boundary between the paths. Only the opening snapshot and a clear need a full status and tracked-file listing. `SandboxNotes.Correction` supplies the whole applicable block on a mode or network change, including replacements. `InstructionCheck` groups task rule read errors under one topic and reports recovery once. `IsTaskUpdate` groups these checks and directory rules with their pending task for compaction and rewind. Project and permission changes stay with the session.

The engine sends it as a developer message (`core.RoleDeveloper`), so the TUI, `uah sessions show`, the auto-reviewer, and the agent benchmark tell it from the user's messages by its role: a `core.DeveloperMessage` event, a `developer` input in the session file. The TUI shows the initial preparation as one notice. For later corrections, the TUI checks `MessageIDPrefix` and `Topic` before grouping adjacent updates by topic. The session file and `uah sessions show` retain separate entries. The auto-reviewer and the benchmark's turn count leave developer messages out. A session from before the developer role has it as a user message; `IsPrepared` recognizes it by its tag there, and the same places treat it the same way.

`Recent.Clone` copies both the path order and the index. While a live input can still be withdrawn, the engine works on that copy. Only a delivered input can change which rules the next request has to send.
<!-- /memoria:section -->

<!-- memoria:section id="adapters" files="blocks.go environment.go workspace.go context/harness/tool-bridge.md" -->
## The adapters

`Modules.Adapters()` gives the engine the adapters in this order. Each built-in block but `workspace` joins the text of its [modules](#modules) that apply, a line apart, in the order `blocks` (`blocks.go`) lists them; the table says what the modules there say. Then each extra module that applies is a block of its own, under its id.

| Adapter | Block |
| --- | --- |
| `Environment` (`environment`) | The shell that runs commands and the operating system, always, at least one line ("Commands run in bash (/bin/bash -c) on Linux."). Models write POSIX sh and GNU flags whatever the shell, so for a shell that is not POSIX (fish, nushell, xonsh, elvish, PowerShell, cmd, csh) it lists the constructs that break and what to write instead, or says to run one `sh -c '…'`. It also lists zsh's glob and word-splitting gotchas, the limits of macOS `/bin/bash` 3.2, and the flags that differ in the BSD tools on macOS and the BSDs. The shell's family comes from its base name. For an environment a service started without the user's, one short line each: after the first line, that `$SHELL` was unset or unusable and uah picked the login shell (`shell-login`) or fell back to `/bin/sh` (`shell-default`); at the end, that the locale is not UTF-8 (`locale`), and which of the user's tool directories exist while `PATH` has none of them (`path`). Nothing is said when the environment is normal. Modules `environment/intro`, `environment/shell-login`, `environment/shell-default`, `environment/<shell>` (`bash`, `sh`, `zsh`, `fish`, `nu`, `xonsh`, `elvish`, `pwsh`, `cmd`, `csh`, `other`), `os/darwin`, `os/bsd`, `os/windows`, `environment/locale`, and `environment/path` |
| `SandboxNotes` (`sandbox`) | What sandboxed commands may write in the session's sandbox mode, including the additional writable roots in workspace-write mode, where the session's private `$TMPDIR` is (writable in every mode, read-only included) and what it is for, including the optional `GOCACHE="$UAH_GO_CACHE"` path for disposable Go builds. On macOS it adds what Seatbelt blocks that a model does not expect: `ps` and `pgrep` (`lsof` works) and, without network, local sockets such as docker's; in read-only with `/bin/bash`, that bash 3.2 ignores `$TMPDIR` for heredocs. The Bash tool's description already says to escalate network commands from the first try, so the block does not repeat it. Without a sandbox (yolo mode, or no sandbox on the system) the block is empty. Modules `sandbox/read-only`, `workspace-write`, `tmpdir`, `bash-heredoc`, `processes`, `local-sockets` |
| `Workspace` (`workspace`) | The git branch, `git status --short` (at most 20 lines), and `git ls-files` by top directory with file counts (at most 40 entries). Each git command has 2 seconds. Git names with invalid UTF-8 bytes use quoted byte escapes in the initial block and later corrections. Change detection still compares the original branch bytes. Outside a git repository the block is empty. This block is code, not modules: it reports git's output under short labels |
| `AgentFiles` (`agent files`) | Lists `Facts.InstructionFiles` from the host prompt, where the [instructions loader](../instructions/README.md#includes) expands `@` lines. More specific rules can apply in subdirectories. Replacement prompts such as a reviewer's report `Facts.OmittedInstructionFiles`. `Facts.InstructionsOff` distinguishes disabled discovery from a workspace with no files. Modules `agent-files`, `agent-files-omitted`, `agent-files-off`, `agent-files-none` |
| `Harness` (`harness`) | How to use the Bash tool's `max_output_length` (its default, `MaxOutputLength`, which the engine passes from uah-core: 40,000 characters, which this does not change): leave it unset when the whole output is needed, set it only for noisy commands and to what will be read, and narrow a command whose output was cut instead of running it again with a bigger limit. Module `harness/output`; and, when the [tool bridge](../engine/README.md#the-tool-bridge) is available (`Facts.ToolBridge`, `when: {tool_bridge: true}`), how to call MCP tools with `uah tool`. The shared `harness/tool-bridge` module covers MCP. Bash describes `computer_use` separately when the run offers it. |
<!-- /memoria:section -->

<!-- memoria:section id="modules" files="module.go catalog.go blocks.go check.go listing.go overrides.go" -->
## Modules

Every text of the built-in blocks is a Markdown file under `context/`, embedded with `go:embed`: the blocks' modules and the library (`library/`). A block's code only computes the facts and joins the modules that apply, so the wording and the conditions live in the files. With the built-ins alone the blocks are byte for byte what round 1 wrote, for every shell, OS, and sandbox mode (a sandboxed session always has its `$TMPDIR`); `TestDefaultsMatchRound1` holds them to it. Round 1 had no text for Linux or for a sandbox without network (the Bash tool's description covers that), so there are no `os/linux` or `sandbox/no-network` modules; a user can add them in `context.d`.

### The format

A module is front matter between `---` lines, then the text:

```markdown
---
id: go
description: Go toolchain notes, caches in the sandbox and running one test
when: {shell: [fish], os: [darwin], sandbox: [read-only], agent: [main, subagent]}
files: [go.mod, go.work]
check: [go, version]
enabled: false
---
Use GOCACHE="$UAH_GO_CACHE" in the Bash command to opt in to a disposable Go build cache.
```

| Key | Value |
| --- | --- |
| `id` | Required: the file's base name without `.md`, lower-case letters, digits, `-` and `_`, at most 40 |
| `description` | Required: 1 to 200 characters, for `uah context` |
| `when` | The facts the session must have, each a list that one value must match, or absent for any: `shell` (`bash`, `zsh`, `sh`, `fish`, `nu`, `xonsh`, `elvish`, `pwsh`, `cmd`, `csh`, `other`), `shell_path` (an absolute path, such as `/bin/bash`), `os` (`runtime.GOOS`), `sandbox` (`read-only`, `workspace-write`, `none`), `agent` (`main`, `subagent`); `shell_source` (`env`, `login`, `default`); and seven booleans, `network` (the sandbox's), `instructions` (whether instruction files were loaded into the system prompt), `instructions_omitted` (whether the system prompt leaves the instruction files out on purpose), `instructions_off` (whether loading instruction files is turned off), `utf8` (whether the locale names UTF-8), `path_minimal` (whether `PATH` has none of the user's tool directories that exist), and `tool_bridge` (whether the session's commands can call MCP tools or Computer Use with `uah tool`) |
| `files` | Workspace paths, one of which must exist: relative, inside the workspace (no `..`, not absolute), with `*` as the only pattern, which matches within one path element |
| `check` | A command as an argv list that must exit 0, such as `[go, version]`; see [Checks](#checks) |
| `enabled` | `false` for a module that applies only when `[context] modules` names its id; true by default |

The schema is strict: an unknown key, a value of the wrong type, or an unknown `when` value is an error (yaml.v3 with `KnownFields`). A module file is at most 16 KiB (`MaxModuleBytes`) and its front matter at most 2 KiB; a list has at most 16 values and a check word at most 256 bytes. A module that does not parse is listed with its error by `uah context` and never applies; the built-ins are pinned by `TestBuiltins`.

The text may use placeholders: `{{shell}}` (the path), `{{shell_name}}` (the family, as the text names it), `{{os}}` (macOS, Linux, …), `{{goos}}`, `{{mode}}` (the sandbox mode, or `none`), `{{tmpdir}}`, `{{workspace}}`, `{{agent}}`, `{{instruction_files}}` (a `- ` list), `{{omitted_instruction_files}}` (a `- ` list of the files the system prompt leaves out), `{{max_output_length}}`, `{{locale}}` (such as `LANG=C`), and `{{missing_path_dirs}}` (a comma-separated list). Every `{{` must start one of them, or the module does not parse. Rendering is one pass: each value goes in as plain text and is never read again, so a value that looks like a placeholder stays as it is. A module whose placeholder has no value in the session, such as `{{tmpdir}}` without a sandbox, does not apply.

### Where modules come from

| Source | Where | Used |
| --- | --- | --- |
| Built-in | Embedded, `context/<path>.md` | In its block. `uah prompts show context/<path>` prints one |
| User replacement | `~/.uah/prompts/context/<path>.md` (the prompts folder next to the user file) | In place of the built-in of the same path, the library's included, for as long as the file exists. One that does not parse, or names no built-in, is listed with its error and the built-in stays |
| Library | Embedded, `context/library/<id>.md`: `go`, `python-venv`, `node`, `rust`, `docker`, `git-lfs`, each `enabled: false` with `files` and a `check` | As a block of its own, once `[context] modules` names its id |
| User extra | `~/.uah/prompts/context.d/*.md` | As a block of its own |
| Project extra | `<workspace>/.uah/context.d/*.md` | As a block of its own, only once trusted |

An extra module's id must be unused by the library and the extras read before it (library, then user, then project); a second one with the same id is listed with an error. A user's module with `enabled: false` is a library module of the user's own: `[context] modules` turns it on, and it replaces nothing, so the library can grow in later versions and reach users whatever they added. At most 64 files are read from a folder. Extra blocks follow the built-in blocks, each under `## <id>`, cut to 4 KiB like any block, and the 16 KiB total still holds.

### Overrides and the reference copies

A replacement pins its module: while the file exists, a later version's text of that module does not reach the session. So `uah prompts init` writes no replacements: it writes every built-in to `~/.uah/prompts/context.defaults/` (`DefaultsDir`), which `Load` never reads, as a reference to copy into `context/`. `Overrides(userDir)` lists the files under `context/` with their errors and marks one `Pinned` when it is byte for byte the built-in; `Status.Pinned` carries the same to `uah context`. `uah prompts status` lists them, and `uah prompts prune` deletes the pinned ones.

### Checks

`Evaluate` decides in this order, so the cheap tests go first and a check runs only for a module that would otherwise apply: the module parses, is enabled, is trusted, matches `when`, matches `files`, has a value for each placeholder, and passes its check. A check never goes through a shell: `ExecChecker` finds `argv[0]` on `PATH` (or takes an absolute path; a relative path with a `/` is refused when the module is parsed), passes the other words as they are, so `;` and `$(…)` are plain text, and runs it with no stdin, its output discarded, and only `PATH` and `HOME` in its environment, killed after 2 seconds (`CheckTimeout`). The caller's wrapper puts it in the sandbox: the engine and `uah context` use a read-only sandbox with no network on the workspace. Without a sandbox (none on the system, or a nil wrapper) checks do not run, so a module with a check does not apply. Each `Modules` instance runs a given check at most once. Preparing after a clear or refreshing sandbox guidance can create a new instance. A module's text is never run.

### Trust

A project module is untrusted until `uah context trust` approves it, like a project hook (`uah hooks trust`): the entry goes to the hook trust file (`~/.uah/trusted-hooks.json`), keyed by the workspace and `TrustKey`, the module's path and the SHA-256 of its content, so a changed file needs trust again. An untrusted module is listed, says so, and its check never runs.

### `uah context`

`uah context` lists every module (built-in, library, user, project, and files that failed) with its block, source, state (`on`, `off`, `untrusted`, `error`), and whether it applies to a new main session in the workspace and why, such as `when.shell: zsh is not fish` or `files: none of go.mod in the workspace` (`Modules.Explain`). A pinned replacement's source says it is identical to the built-in. The session's facts come from the same settings a session would use (`app.PreviewContext`). `--show` prints the context a new main session and a read-only subagent would get, and `--json` prints the list (and with `--show` the two contexts) as JSON. `uah context trust` trusts the workspace's project modules as they are now.
<!-- /memoria:section -->

## Tests

| Test | Pins |
| --- | --- |
| `TestPrepare` | The adapters' order, no section for an empty block, no message when every block is empty, the per-adapter cap and an adapter's own cap, and the total cap |
| `TestWorkspace` | No block outside a repository, and the branch, the status, and the listing inside one |
| `TestCurrentCheckout_AsksGitOnlyWhenARepositoryIsNear` | A plain folder starts no git; a repository, a folder below one, a link into one, a Git directory that is its own work tree and `GIT_DIR` do |
| `TestHarness` | The guidance names `max_output_length` and its default, and no default when none is given |
| `TestAgentFiles` | The loaded files in order, guidance for additional directory rules, omitted files and disabled discovery |
| `TestEnvironmentName`, `TestEnvironmentPrepare`, `TestShellClaims` | Each shell family's and OS's lines; the last runs each fish and zsh "fails / use instead" claim in the installed shell and skips a shell that is missing |
| `TestEnvironmentStripped`, `TestWithEnvironment` | No extra line in a normal environment, and one line each for a login or default shell, a locale that is not UTF-8 (set or unset), and a minimal `PATH`; the facts `WithEnvironment` reads from getenv |
| `TestSandboxNotesName`, `TestSandboxNotesPrepare`, `TestSandboxNotesCorrectionWithOverrides` | The block in each sandbox mode, with and without network and `$TMPDIR`, on macOS and Linux, the bash 3.2 heredoc line only where it applies, and no block without a sandbox |
| `TestParseModule` | The schema: an unknown key (also in `when`), a string where argv belongs, the id, the description, unknown `when` values, a relative check path, `files` outside the workspace or with patterns other than `*`, unknown placeholders and stray `{{`, and the size caps |
| `TestBuiltins` | Every built-in parses and belongs to a block, and the library ships turned off |
| `TestRender` | A value is inserted as text, and a placeholder without a value keeps the module out |
| `TestOverrides` | A user file replaces a built-in (the library's too); a broken one, or one for no built-in, is listed with its error and the built-in stays |
| `TestExtras` | `[context] modules` turns on a library module whose files and check match; user modules and `when.agent`; an untrusted project module is not used and its check never runs; a trusted one is; a taken id; a check runs once |
| `TestTrustKey` | The key changes with the content |
| `TestUserLibrary` | A user's module with `enabled: false` stays off until `[context] modules` names it, and replaces no built-in |
| `TestPinnedOverrides` | `Overrides` lists the replacements, a copy of a built-in or a library module as pinned, an edited one and a broken one not; `Explain` marks the pinned one |
| `TestExecChecker` | argv runs without a shell (`;` and `$(…)` reach the command as words, and nothing they name runs), `argv[0]` found on `PATH` before the sandbox wraps it, a deadline stopping the check as `CheckTimeout` does, no wrapper no check |
| `TestExplain` | The listing's order, blocks, and reasons |
| `TestDefaultsMatchRound1` | Compares 124 historical cases with the built-ins. The intentional differences from the recorded fixture cover checking subdirectory instructions and opting in to a disposable Go build cache |
| `TestRecentCorrections`, `TestCheckoutDistinguishesDetachedCommits`, `TestCheckoutBranchBytes` | Keeps current updates within the path budget and distinguishes a detached revision change from a new commit on the same branch. Branch names stay valid UTF-8 in the model input |

`internal/app/context_test.go` pins `uah context`'s preview (the user's and project's modules, `[context] modules`, trust and a changed file) and a check in the real read-only sandbox, which cannot write the workspace; `cmd/uah/context_test.go` the command's table, `--json`, `--show`, and `trust`; `cmd/uah/prompts_test.go` that `uah prompts init` writes the modules to `context.defaults` and no replacement, `uah prompts show context/<path>` prints one, and `uah prompts status` and `prune` list and delete the replacements identical to the built-in. `TestUserGuide` keeps [the user guide](../../docs/context-preparation.md) complete: a library table row for each library module, and every key and placeholder; `internal/systemskills` holds the `uah-customization` skill to the same schema.
