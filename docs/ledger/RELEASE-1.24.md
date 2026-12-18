# uah v1.24.3 · release draft

- [x] Scope confirmed from v1.24.2 through `1eaf969f` with published uah-core v0.16.0. The patch keeps the v1.24 artwork.
- [x] Changelog and measurements checked against the application, the library and a new interleaved comparison with the P20 baseline. The headline comparison uses `1eaf6ffe`.
- [ ] Candidate commit recorded. Preflight, build, tests, lint, Memoria and host archive passed.
- [ ] Publication approved. Main CI and documentation passed on that commit. Check agentbench if triggered.
- [ ] Tag and release body verified. All four archives and checksums verified.
- [ ] Homebrew tested and published. AUR built and staged. Record signing status separately.
- [ ] Ledger updated, draft links replaced, draft removed and scratch cleaned.

<!-- release-notes -->

## Sessions

- **Name a session.** `/rename <name>` names the session. The picker, `uah sessions` and the terminal title then show the name instead of the first message, and typing part of it in the picker finds the session. The name stays across resumes and holds up to 80 characters. `/rename` alone clears it: the first Enter leaves `/rename ` in the prompt, and a second Enter clears the name.
- **Empty the scratch of idle sessions.** `uah sessions prune --scratch` previews what commands left in each idle session's `$TMPDIR` and the auto-reviewer's `review-tmp`, with sizes and last use. Add `--delete` to empty the scratch of sessions idle longer than `--older-than` (14 days by default). Uah takes the same locks as `--caches`, so an open session, a busy child or a background job keeps its scratch. It moves the contents aside under the locks and deletes them afterwards. It never follows a link and leaves mount points in place. When you resume an emptied session, the agent's next message says once that its `$TMPDIR` was emptied. Nothing runs automatically.
- **Keep the picker cache available.** The picker now releases its cache lock before it closes the directory. Before, a child process that inherited the descriptor could hold the lock, and other pickers then skipped the cache.

## Commands and the sandbox

- **Faster commands on macOS, with a durability change.** The session log and uah-core v0.16.0's capture files now sync with a write barrier (`F_BARRIERFSYNC`) instead of a full drive flush. A turn with eight `/bin/sh` commands took **204.8 → 68.8 ms**. A crash of uah still loses nothing. **A power loss or kernel panic can now lose the last records of a session**, but recovery still sees a complete prefix of it. A full flush still comes before a call's effects: before dispatch, and before PreToolUse or PermissionRequest hooks see a response with calls. Linux still uses `fsync`. [Details](https://github.com/viktordanov/uah/blob/v1.24.3/docs/design/state.md#syncing-the-session-file)
- **fish starts from a snapshot.** With the sandbox on and fish 4 or later, a session runs your fish configuration once, in the background during its first turn, and keeps what it set up: variables, `PATH`, functions, event handlers and `fish_function_path`. Sandboxed commands then start fish with `--no-config` and that snapshot. With the barrier syncs above, a turn with eight fish commands took **237.7 → 74.3 ms** with a real configuration. Commands outside the sandbox still read your configuration, because fish started with `--no-config` does not save universal variables. Uah checks the snapshot against fish with your configuration and falls back to the configuration for each command when they differ, or when the configuration changes directory or `ulimit`, needs its own file or takes over five seconds. A configuration change reaches a session when you resume it. [Details](https://github.com/viktordanov/uah/blob/v1.24.3/docs/guide.md#16-the-shell-commands-run-in)
- **Fix: the session's `bin` directory stays read-only.** The directory that puts `uah tool` first on `PATH` is now read-only to sandboxed commands, also inside a writable root. Under `uah exec --ephemeral` it lies in `$TMPDIR`. With an MCP server or Computer Use, a sandboxed command could put a program there, and the next command that a rule ran outside the sandbox would run it.

## Agents and the transcript

- **Subagents share their parent's prompt cache.** Every subagent now gets its parent's tools in the same order, so its first request starts with the same bytes as the parent's. A tool the child may not use, such as `request_user_input`, stays listed and its call is refused. A fresh subagent's first request now shares 38,740 bytes with its parent's, about 9,700 tokens a prefix cache can serve (estimated as bytes / 4). Before, it shared none.
- **Smoother streaming and `/status`.** A streaming answer with citations strips them only from the new text: a frame took **0.523 → 0.054 ms** and allocated 4.1 MB → 50 KB. A repeated `/status` or `/usage` reads only the runs that changed, **168 → 2.8 ms** on a 100-run session. Ticks with 50 running subagents allocate 275 → 109 KB. With **Fold finished runs** on, a change inside a folded run, such as a subagent that still works, redraws only the fold's header.
- **Less work per request.** The auto-reviewer builds its view of the conversation when a review reads it or the run ends, not with every request. On 1,500 calls the per-request hook took 1.08 ms → under 1 µs and allocated 3.2 MB → 48 bytes.
- **Smaller idle processes.** modernc SQLite v1.64.0 no longer parses `/etc/services` at start. An idle `uah exec` held **3.78 → 2.13 MiB** of live heap, and `uah --version` took 10.4 → 8.1 ms.

## Performance since v1.24.2

[Four interleaved rounds](https://github.com/viktordanov/uah/blob/v1.24.3/docs/ledger/P20-baseline/README.md#release-v1243-compared-with-the-baseline) compared the P20 baseline `1eaf6ffe` (v1.24.2 with `/rename` and code cleanups, uah-core v0.15.2) with the release sources `1eaf969f` (uah-core v0.16.0). They ran on an Apple M4 Max with Go 1.27.5, macOS 27.4 and fish 4.9.3, with overlapping load (1.2–3.2). The model is a local fake, so times exclude it. Fish rows use the owner's configuration after the session's snapshot.

| Measure | `1eaf6ffe` | v1.24.3 sources |
| --- | ---: | ---: |
| Turn with 1 command, `/bin/sh` | 78.9 ms | 52.4 ms |
| Turn with 8 commands, `/bin/sh` | 204.8 ms | 68.8 ms |
| Turn with 1 command, fish | 137.4 ms | 61.2 ms |
| Turn with 8 commands, fish | 237.7 ms | 74.3 ms |
| Streaming frame with citations | 0.523 ms, 4.1 MB | 0.054 ms, 50 KB |
| Idle `uah exec`: live heap, RSS | 3.78 MiB, 53.3 MiB | 2.13 MiB, 49.9 MiB |
| Resume, 10,000 records: peak heap | 10.3 MB | 7.1 MB |
| `uah exec` to its first request | 53.4 ms | 47.7 ms |
| Package init | 5.8 ms | 3.8 ms |

- The repeated `/status` figure comes from `BenchmarkCacheStats` in the release build, which runs the old full load and the new incremental read side by side on 100 runs with 10 turns each. The first `/status` of a session costs the same as before.
- A session's first fish turn still reads the configuration while the snapshot is taken. First frames and resume CPU changed by less than 4%. [All samples](https://github.com/viktordanov/uah/blob/v1.24.3/docs/ledger/P20-baseline/release-1.24.3.csv)

**Full Changelog** [v1.24.2...v1.24.3](https://github.com/viktordanov/uah/compare/v1.24.2...v1.24.3)
