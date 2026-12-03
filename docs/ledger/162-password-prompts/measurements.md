# 162 · Measurements

Measured 2026-12-03 on macOS (Darwin 27.3), uah v1.19.0, OpenSSH 10.5p1, sudo 1.9.17p2, git 2.54.0 (Apple Git-157). They answer the four open questions in [shell-prompts.md](../../design/shell-prompts.md) and test the provenance check of its first design. No real password or passphrase was typed, stored, or printed. The ssh tests used a throwaway ed25519 key with a random passphrase, made in a temporary directory and deleted afterwards. The test programs were a small Go askpass helper, a Python socket server that does the bridge's checks, and a probe that opens `/dev/tty`.

## 1. A command that opens `/dev/tty`

The probe prints its process group and session, opens `/dev/tty`, writes a prompt to it, and reads it.

| Where | Result |
| --- | --- |
| No terminal (an agent's shell) | `open /dev/tty`: `Device not configured` (ENXIO) at once |
| `uah exec` in a terminal (tmux), in the workspace-write sandbox | `open /dev/tty`: `Operation not permitted` (EPERM) at once, exit 3. The command is in uah's session (sid = the login shell's), so it has uah's terminal, but Seatbelt refuses it |
| The TUI, in the sandbox | The same EPERM, exit 3 |
| The TUI, outside the sandbox (the session was in auto mode, and the auto-reviewer approved the escalation: "auto-approved · medium risk") | `open` succeeds; `tcgetpgrp` shows the command in a **background** process group. Its write lands on uah's screen: `PROBE-PROMPT (type nothing)>` was drawn under the composer. The read stops the process (`ps` state `T`, SIGTTIN). The TUI showed `Running 1 command (51s • esc to interrupt)` and did not time out. esc esc printed `Stopping … esc again to force`. The process group was gone within about 12 s, and the turn ended `■ interrupted`. The stray prompt text stayed on screen until the next redraw |
| An emulation of uah-core's start outside the sandbox (`Setpgid`, stdin `/dev/null`, output to a file), in a terminal | The same: `BACKGROUND`, the prompt on the terminal, state `T` after 10 s; SIGTERM to the group ended it (-15) |

The model wrote the escalated command as `rtk proxy python3 …`, because the owner's instructions ask for the `rtk` prefix (`ps` showed `rtk proxy` stopped with the probe). A rule that looks at a command's first word must first take off such wrappers.

A command started in a new session (`setsid`, Step 0 of the design), emulated in a terminal: the probe printed `pgid=sid`, and `open /dev/tty` failed with `Device not configured` after 0.01 s. `sudo -k true` failed after 0.03 s with `sudo: a terminal is required to read the password; either use the -S option to read from standard input or configure an askpass helper`.

From the code: a foreground Bash call has no timeout (uah-core `harness/tool/bash`, `internal/engine/embedded/shelltool.go`). It ends when the command exits or the user interrupts. On Linux, bubblewrap starts sandboxed commands with `--new-session` (`internal/sandbox/bwrap.go`), so they have no terminal. Unsandboxed commands get `Setpgid` only (uah-core `harness/primitives/process.go:617`), as on macOS. Linux was not measured.

## 2. Who runs the helper, and what the server can see

The server did what the bridge does: it reads the request, then gets the peer's PID (`LOCAL_PEERPID`), walks the parents, and gets each executable with `proc_pidpath`.

| Asker | Peer chain the server saw | Prompt (argv[1]) | `SSH_ASKPASS_PROMPT` | Helper's stdout |
| --- | --- | --- | --- | --- |
| `ssh-keygen -y -f k/key` | helper ← `/usr/bin/ssh-keygen` ← zsh | `Enter passphrase for "k/key": ` | empty | pipe |
| `ssh-add k/key` | helper ← `/usr/bin/ssh-add` ← zsh | `Enter passphrase for k/key: ` | empty | pipe |
| `sudo -A -k true` | helper ← `/usr/bin/sudo` ← zsh | `Password:` | empty | pipe |
| `git ls-remote http://127.0.0.1:…` (a local server that answers 401) | helper ← `…/Xcode…/git-core/git-remote-http` ← git ← git | `Username for 'http://127.0.0.1:18462': ` | empty | pipe |

- `proc_pidpath` works on the setuid-root `sudo` from a normal user process.
- macOS gives another process's argv (`KERN_PROCARGS2`), but **not its environment**. The environment was empty even for a same-user `sleep` started with a test variable, and `ps eww` showed no environment either. sudo's arguments were not readable (errno 22). So the bridge cannot see `SSH_AUTH_SOCK`, `SSH_ASKPASS`, or `SUDO_ASKPASS` in the asker.
- `LOCAL_PEERPID` on macOS named the process that last sent on the socket, not the one that connected. A forked child that sent was reported as itself.
- The single `sudo -A` run with a refusing helper printed `sudo: no password was provided` and `sudo: a password is required`, exit 1. The unified log for `sudo` in that minute has only Default and debug lines: `SmartCard - User … is not paired with any smartcard` and `OpenDirectory - Error obtaining the authtok`. It has no "incorrect password attempt" line.
- On Linux, `/proc/<pid>/exe` and `SO_PEERCRED` were not measured. They are to check on Linux.

## 2b. Attacks on a bridge-side check

The check that the review proposed, at the bridge: the peer is the trusted helper, its parent is ssh or sudo, and the prompt looks like a key passphrase. Version 1 checked the parent only in the helper, which any command can skip.

1. **A forked child sends, the parent execs the helper.** `SSH_ASKPASS` named an attacker script. It connected, forked a child that sent a passphrase request, and exec'd the trusted helper. Refused, because macOS reported the child (Python) as the peer.
2. **A child only reads, the parent sends a large request and then execs the helper.** The request was about 15 MB, which is slow to parse. The server looked up the sender after it parsed, as `bridge.handle` does. In 2 of 3 runs, it saw the trusted helper with `/usr/bin/ssh-keygen` as parent and answered. The forked child got the answer: `ok=True answer length=24`, the throwaway passphrase. The asker's argv looked normal (`ssh-keygen -y -f k/key`).

Result: a peer's PID, executable, and parent, looked up after the fact, do not prove which program will read the answer.

## 2c. Where an unlocked key goes

`SSH_AUTH_SOCK=fa.sock ssh-add k/key` was run with a fake agent, a socket that logs only each message's type and size. Every server check passed: helper ← `/usr/bin/ssh-add`, a passphrase prompt. The real ssh-add then sent `message type 17 SSH2_AGENTC_ADD_IDENTITY (carries the private key), 133 bytes` to the socket that the command chose. The prompt, the asker, and the key were all genuine. The command's environment decided where the decrypted key went.

## 3. sudo in the sandbox

| Where | `/usr/bin/sudo -n true` |
| --- | --- |
| Outside any sandbox (an agent's shell) | `sudo: a password is required`, exit 1 |
| uah's workspace-write Seatbelt sandbox (`uah exec`, no escalation) | `zsh:1: operation not permitted: /usr/bin/sudo`, exit 127. Seatbelt refuses to exec the setuid binary |

On Linux (from source and manuals, not measured): bubblewrap sets `PR_SET_NO_NEW_PRIVS` and a user namespace (`--unshare-user`), so the setuid bit has no effect. sudo stops with its "no new privileges" error (sudo(8), DIAGNOSTICS). So sudo runs only outside the sandbox, after an approval.

## 4. The TUI

- The TUI does not use the bubbles `textinput`. The composer is uah's own (`internal/tui/composer`). The approval overlay and the question panel have their own key maps (`onApprovalKey`, `questionIntent`; `internal/tui/README.md`). A masked field is new code: a small buffer in the overlay's state, shown as dots, outside the composer, its draft, and its history.
- An approval travels as `session.ApprovalRequested`, an event in the session's stream, and returns through `Session.Resolve(id, approval.Answer)` (`internal/session/approvals.go`). Before the user, a `PermissionRequest` hook may allow or block it. In auto mode, the auto-reviewer decides (`approval.ModeAuto`, `ReviewerDecides`). Section 1 shows it approving an escalation. A non-interactive session (`uah exec`) declines at once. A subagent's approval goes through its parent's `Ask`, its justification prefixed with `agent <nickname>:` (`internal/agents/ask.go`).
- An approval has no timeout. It waits until it is answered, the run's context ends (esc esc), or the session closes. While one waits, the TUI shows that session's screen, and the program status (OSC 7501) reports `blocked` with `kind=permission`, which a terminal can show in a tab or list.
- One TUI holds one session. ctrl+s and the picker close the current session before they open another (`switchTo` in `internal/tui/bubble/effects.go`), and a closing session declines its waiting approvals (`Session.ask` returns `Decline` on `done`). Another session is another TUI, in another terminal tab.
