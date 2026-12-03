# Password prompts in the agent's commands

Status: version 2, 2026-12-03, not built. Ledger item 162. Version 1 (2026-12-01) was research only. Version 2 measures its four open questions on macOS, fixes three flaws that a review found, and changes the design. The numbers and outputs are in [measurements.md](../ledger/162-password-prompts/measurements.md). Checked: OpenSSH 10.5p1, sudo 1.9.17p2, git 2.54.0, uah v1.19.0, macOS. Linux was checked from source only.

A command the agent runs can stop at a prompt: `sudo` for a password, `ssh` or `ssh-add` for a key's passphrase, `git` for an HTTPS login. The owner asked (2026-12-01) whether the user can answer such a prompt without breaking the flow, as shell-native as possible, and without the answer reaching the transcript, the model, the session file, the history, or the logs.

1. [Today, measured](#today-measured)
2. [What the shell offers](#what-the-shell-offers)
3. [Why version 1 was not safe](#why-version-1-was-not-safe)
4. [Step 0: no terminal for commands](#step-0-no-terminal-for-commands)
5. [Step 1: sudo, when uah starts it](#step-1-sudo-when-uah-starts-it)
6. [The prompt in the TUI](#the-prompt-in-the-tui)
7. [ssh and git: left out](#ssh-and-git-left-out)
8. [Threat model](#threat-model)
9. [Verdict, and when not to build it](#verdict-and-when-not-to-build-it)

## Today, measured

uah-core starts each command in its own process group (`Setpgid`), with stdin a pipe or nothing and its output captured. The command stays in uah's session, so it has uah's terminal as its controlling terminal.

- **In the sandbox** (macOS Seatbelt), `open("/dev/tty")` fails at once with EPERM, both in `uah exec` and in the TUI. sudo cannot run there at all: `zsh: operation not permitted: /usr/bin/sudo`, because Seatbelt refuses to exec a setuid binary. On Linux, bubblewrap gives commands no terminal (`--new-session`) and sets no-new-privileges, so sudo fails there too (from source).
- **Outside the sandbox**, after an approval, a program that reads `/dev/tty` is in a background process group. Its prompt is drawn over the TUI (`PROBE-PROMPT (type nothing)>` appeared under the composer). Its read stops it with SIGTTIN (state `T`). The TUI showed `Running 1 command (51s …)` with no timeout, until esc esc stopped it. sudo, ssh, and `passwd` all read `/dev/tty` this way.

So today a password prompt fails fast in the sandbox. Outside it, the prompt hangs until the user interrupts, and it leaves text on the screen.

## What the shell offers

Most programs that ask for secrets take a helper program, an *askpass*, which they run instead of reading the terminal. The helper gets the prompt text as its only argument and prints the answer on stdout, which is a pipe to the program. The asker runs the helper as one executable, not as a command line.

| Program | Hook | Who runs the helper (measured) |
| --- | --- | --- |
| `sudo` | `SUDO_ASKPASS` with `-A` | `/usr/bin/sudo` itself. Prompt `Password:` |
| `ssh`, `ssh-add`, `ssh-keygen` | `SSH_ASKPASS` with `SSH_ASKPASS_REQUIRE=force` | The tool itself. Prompt `Enter passphrase for …`. `SSH_ASKPASS_PROMPT` is empty for passphrases (it is only `confirm` or `none`) |
| `git` over HTTPS | `GIT_ASKPASS` | `git-remote-http`. Prompt `Username for 'http://…':` |

Neither Codex nor Claude Code answers a command's password prompt for the user (version 1). Codex sets `GIT_TERMINAL_PROMPT=0` on the git commands it runs itself (`codex-rs/worktree/src/git.rs`), and a code search of openai/codex at rust-v0.172.0 finds no `SSH_ASKPASS`. Claude Code's binary lists `SUDO_ASKPASS` among variables that make a program run another program.

## Why version 1 was not safe

Version 1 put `uah askpass` in every command's environment. The helper checked its own parent (sudo or an ssh tool) and asked the TUI over the session's tool bridge. The review found three flaws, and the measurements confirm them:

1. **One executable.** sudo and OpenSSH run the variable as a single path, so `uah askpass` cannot be the value. Fixed below with a symlink `uah-askpass` to the uah binary, which selects askpass mode by `argv[0]`.
2. **Who sent the request.** Every command has the socket and `UAH_TOOL_TOKEN`, so a check in the helper proves nothing. The review proposed checking at the bridge instead. That is not sound either: looking up the sender's PID, executable, and parent after the request does not prove who reads the answer. A test asker connected, forked a child to read, sent a large request, and exec'd the trusted helper. In 2 of 3 runs, the server saw the helper with `/usr/bin/ssh-keygen` as parent, answered, and the child got the throwaway passphrase. Also, macOS does not show another process's environment to the bridge (measured), so the bridge cannot check which askpass the program was told to run. Fixed below for sudo only: uah starts sudo itself, so no attacker program can come between sudo and the helper.
3. **ssh remote passwords**, and more: what ssh does with an unlocked key is decided by the command. Not fixable at the bridge, so ssh is left out (see below).

## Step 0: no terminal for commands

Start every command in a new session (`Setsid`, which is also a new process group, so stopping the group still works) instead of `Setpgid` only, in uah-core's `harness/primitives/process.go`. This is a change to uah-core, outside uah. It is what bubblewrap's `--new-session` already does on Linux. Measured with uah-core's start emulated in a terminal, in a new session: the probe's `open /dev/tty` failed with ENXIO in 0.01 s, and `sudo -k true` failed in 0.03 s.

- Then `/dev/tty` fails at once (ENXIO) for every command, sandboxed or not.
- sudo fails at once with "a terminal is required to read the password; either use the -S option to read from standard input or configure an askpass helper".
- ssh uses its askpass or fails.
- Nothing draws over the TUI, and nothing stops until esc esc.

The model reads the error and can ask the user to run the command. This step is small, and it helps every program that reads the terminal (`passwd`, `mysql -p`, a terminal pinentry). It is worth doing even if nothing else is built.

## Step 1: sudo, when uah starts it

The rule: only a command that uah itself starts may ask, with an environment that uah built.

1. **Which commands.** The command must already be approved to run outside the sandbox, as today. It must also be **one plain `sudo` call**: `rules.Words` parses it as one simple command of literal words, its first word is `sudo`, and its options are only `-u user`, `-g group`, `-H`, `-i`, `-s`, and `--`. Anything else, such as `-S`, `-A`, `-p`, `-E`, `-e`, `-l`, `-v`, `-k`, a variable assignment, a pipe, a redirect, or `cd x && sudo …`, runs as today. After Step 0, sudo then fails fast. The check first takes off the pass-through wrappers that `cmdparse.Strip` knows (`rtk`, `rtk proxy`). The owner's instructions make the model write `rtk proxy …`, as the measured TUI run shows, so without this step Step 1 would never apply to the owner's commands.
2. **How uah starts it.** uah runs `/usr/bin/sudo -A -k <options> -- <words>` by argv, with no shell. uah-core's process start already takes a path and arguments. The environment is the session's command environment without `LD_*`, `DYLD_*`, `BASH_ENV`, and `ENV`, plus two variables: `SUDO_ASKPASS=<opsDir>/bin/uah-askpass` and `UAH_ASKPASS_TOKEN`, a random one-time token. uah records sudo's PID and start time.
3. **`-k`.** sudo neither reads nor writes its credential cache (sudo(8)). A correct password therefore leaves no ticket that a later command could use without a password.
4. **The helper.** `uah-askpass` is a symlink to the uah binary in `<opsDir>/bin`, next to the `uah` link that the bridge already makes there (`bridgeBin`), outside every writable root. When `argv[0]` is `uah-askpass`, uah connects to the session's socket and sends the token. It prints the answer to stdout and exits 0, or exits 1 on a refusal. It does not use its prompt argument. On Linux it first makes itself non-dumpable. A separate binary would work too, but it adds an artifact to brew and the AUR and gives no extra safety.
5. **The bridge.** A new op, `askpass`, separate from `call`. It emits no `ToolBridgeCalled` event and runs no PreToolUse hook or tool policy. It answers only when all of these are true:
   - The token matches a sudo that uah started and that is still running.
   - The token has been used fewer than 3 times, which is sudo's number of tries.
   - The sender's parent is that sudo, by PID and start time.
   - The sender's executable is uah's own.

   Otherwise it refuses, and no dialog shows.

This is sound because the command never chooses sudo's askpass, its environment, or what runs between sudo and the helper. uah chooses all three. sudo is setuid root, so the user's processes cannot trace it or inject code into it. While sudo authenticates, its only child is the helper.

## The prompt in the TUI

- **Where.** In the approval area, as an approval shows, without taking the screen. The words are uah's own, never the program's prompt text, which `-p` or a forged argument could set. For example: "sudo asks for the login password of `<user>` to run as root: `apt install foo`". Under it are the agent, or a subagent's nickname, and the command's justification.
- **The field.** A masked field, new code in the overlay's state, because the TUI has its own composer and does not use bubbles `textinput`. Typed characters and a paste go into the field and show as dots. enter sends. esc refuses: the helper exits 1, and sudo says "no password was provided". After a wrong password, sudo runs the helper again, and the prompt says "try 2 of 3".
- **The secret's path.** The key handler puts the secret in the field's buffer. A new `Session.AnswerSecret(id, []byte)` takes it to the waiting bridge request, then the helper's stdout takes it to sudo. The secret is never in an event, in `approval.Answer`, the transcript, the session file, the draft, the prompt history, or a log. uah clears the buffer after use. In Go, this clearing is best effort.
- **Who answers.** Only the person at the TUI. A `PermissionRequest` hook, the auto-reviewer of auto mode, and saved rules never answer it. The measurements show that the auto-reviewer approves escalations by itself, so the password prompt can be the first time the person sees the command, and it must show the whole command. In `uah exec`, or a session with no person, the bridge refuses at once and sudo fails. A subagent's prompt reaches the person through its parent, as its approvals do (`internal/agents/ask.go`).
- **Waiting.** As an approval waits: uah sets no timeout. The TUI shows the session's screen, and the program status reports `blocked`, so a terminal tab can show it while the person works in another tab. One TUI holds one session: ctrl+s closes the current session before it opens another (`switchTo`), and closing declines what waits, so the prompt is refused and sudo fails. The prompt ends when the person answers or refuses, or when the command is interrupted or the session closes. Whether sudo's own password timeout applies to an askpass is still to check.

## ssh and git: left out

**ssh key passphrases** are not built. The measurements show three problems:

- The command decides where the unlocked key goes. In the test, `SSH_AUTH_SOCK=fa.sock ssh-add k/key` passed every check that the bridge could make: a real `/usr/bin/ssh-add`, a genuine passphrase prompt, and a real key. ssh-add then sent the decrypted key (`SSH2_AGENTC_ADD_IDENTITY`, 133 bytes) to the socket that the command chose. Other routes do the same: `ssh-keygen -p -N ''`, which writes the key without a passphrase; `ssh -o IdentityAgent=… -o AddKeysToAgent=yes`; and `LD_PRELOAD` on Linux or `DYLD_INSERT_LIBRARIES` into a Homebrew ssh.
- The bridge cannot see the asker's environment on macOS.
- The prompt text arrives as an argument, which an attacker can forge (see version 1's flaw 2).

The ssh tools are usually started by git, not by uah, so uah cannot start them itself as it starts sudo.

- **Remote passwords and keyboard-interactive prompts** are out: the answer goes to a host that the agent chose. Their prompts can be told apart from a passphrase prompt, because ssh puts `(user@host) ` before a server's text and writes `user@host's password: ` for passwords. But the text can be forged, so this does not help.
- **What to do instead.** The user loads keys into their own ssh-agent, in their own terminal, with `ssh-add`, or on macOS with `ssh-add --apple-use-keychain`. Commands outside the sandbox then use the key through `SSH_AUTH_SOCK`. This was not measured here. After Step 0, an ssh that needs a passphrase fails at once instead of hanging.
- **A possible later case.** A plain `ssh-add <file>` that uah starts itself, with `SSH_AUTH_SOCK` taken from uah's own environment. This is the same pattern as sudo, and it is not in this scope.

**git over HTTPS** stays out, as in version 1. git can be made to print or store a credential, and tokens in a credential helper are the usual way.

## Threat model

| Who asks | What they could get | What stops them |
| --- | --- | --- |
| The model or a prompt injection, through a command in the sandbox | The user's password, from a fake dialog | sudo cannot run in the sandbox (measured). The bridge answers only a helper whose parent is a sudo that uah started. The dialog uses uah's own words |
| A command that sets `SUDO_ASKPASS` itself, or runs `uah-askpass` | The password on its own stdout | uah puts the askpass and the token only in the environment of the sudo that uah starts. Without the token, the bridge refuses |
| A command that races the bridge: it connects, forks, and execs the helper (this won 2 of 3 times against a bridge-side check of the sender and its parent) | The answer, through a forked copy of the socket | The sender's parent must be the sudo that uah started, by PID and start time. No command runs between that sudo and its helper |
| A background process from an earlier approved command (same user, no sandbox) | The token, from `/proc/<pid>/environ` on Linux | The token is not enough: the parent check still fails. The helper is non-dumpable on Linux. macOS hides the environment (measured) |
| The approved command itself, once it runs as root | Anything | Nothing can stop it. Root is beyond any check, so the approval is the boundary, and the prompt comes only after it |
| A later command that uses sudo's cached ticket | Root for 5 minutes without a prompt | `-k`: no ticket is read or written |
| ssh, ssh-add, ssh-keygen | The unlocked key or a remote password | Not built |
| Anything that keeps data at rest (logs, transcript, session file, history, hooks, the auto-reviewer) | The secret, kept | The secret never enters an event or an approval answer. It goes from the field directly to the waiting request |

## Verdict, and when not to build it

**Build Step 0 now.** It stops a hang and garbage on the screen for every program that reads the terminal, and it needs no new trust.

**Build Step 1 (plain `sudo` commands) if the owner accepts its scope.** It is safe because uah, not the command, starts sudo. It covers `sudo apt install foo` and `sudo -u postgres psql -c …`. It does not cover sudo inside a script or an installer.

**Do not build ssh key passphrases, ssh remote passwords, or git HTTPS.** No check that the bridge can make controls what the program does with the secret.

Recommend **not** building Step 1 in any of these cases:

- **The owner needs sudo inside scripts and installers** (`make install`, `brew`, an `install.sh`). The plain-`sudo` rule cannot reach them. To reach them, `SUDO_ASKPASS` would have to go into every command's environment, which the race above makes unsafe. Build Step 0 only, and let the model ask the user to run such commands.
- **Plain `sudo …` commands are rare in the owner's sessions.** They were not counted here. Step 0 is then enough.
- **The person rarely reads the escalated commands**, for example because auto mode approves them. The password prompt then gives root to a command that nobody read, unless the prompt shows the command in full and the person reads it there.
- **On Linux, a check fails:** `SO_PEERCRED`, or reading the helper's `/proc/<pid>/exe`. Measure both before building.
- **The model's commands reach uah in forms that the plain-`sudo` check does not take apart.** Wrappers other than `rtk` would hide sudo the same way. Count how the owner's sessions write sudo before building.
