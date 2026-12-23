# State storage: decision record

Update, 2026-09-25: uah keeps its state in its own home, `~/.uah` (ledger item 43), no longer in the directory it shared with uagent; the first start copies uah's part of `~/.local/state/unreal-agent` there. The paths below are relative to that directory.

Update, 2026-09-29: the sidecar also keeps what finds a session and tells that it changed, without the index: `workspace`, `first_prompt`, `last_activity`, and `last_sequence` (ledger items 55 and 56; see [sessions](../../internal/session/README.md#files-and-history)).

Update, 2026-09-30: the sidecar also keeps the session's unsent messages, `queued`, so quitting while messages wait loses none; resuming queues them again (ledger item 80; see [sessions](../../internal/session/README.md#messages-queue-steer-interrupt)).

Update, 2026-12-04: the sidecar also keeps the messages held for the next run, `held` (a `/review`'s findings, a `!` command's record, a goal note), so a session closed before its next message, such as `uah review`'s, loses none; resuming holds them again, and a session with `held` counts as used for `--last` and `--session-id` (ledger item 166; see [sessions](../../internal/session/README.md#messages-queue-steer-interrupt)).

On 13 December 2026 the session sidecar gained `clear_pending` and an optional `clear_id`. An accepted `/clear` survives closing during preparation, with or without queued messages. The replacement developer message carries the same request ID. On restart a matching journal entry restores unanswered input, and a matching completed compaction retires a stale request. A newer clear supersedes the older request. An idle clear discards earlier input. Older sidecars and journal entries remain readable without request IDs. See [settings and compaction](../../internal/session/README.md#settings-and-compaction).

Update, 2026-10-01: the embedded engine writes the session file itself, in the runner's format, and syncs it in groups, not after each record (ledger item 88; see [syncing the session file](#syncing-the-session-file)).

Status: built, 2026-09-24. The sidecar (with `source`) and the index (`internal/store`, `<state>/uah.db`) are implemented. As built, the index has no `sessions` table: sessions are folded from the `runs` rows at query time, the same way the file scan folds them, and a test checks the two agree. Listing falls back to the file scan when the index cannot be opened. `/status` draws a 12-week activity heatmap from it, and `uah sessions --search` uses its full-text table.

1. [What is stored today](#what-is-stored-today)
2. [How other harnesses store state](#how-other-harnesses-store-state)
3. [What the harness needs to read](#what-the-harness-needs-to-read)
4. [Options](#options)
5. [Decision](#decision)
6. [Design of the index](#design-of-the-index)
7. [When to build it](#when-to-build-it)

## What is stored today

Paths are relative to the uah state directory, which defaults to `~/.uah`. The [session index](../../internal/store/README.md) and picker cache can both be rebuilt from the stored files.

| Path | Written by | Contents | Role |
| --- | --- | --- | --- |
| `sessions/<id>.session.jsonl` | the runner | Every input, turn, model response, and tool status of a session, appended during runs, and operation records with each operation's latest state. uah's embedded engine (`checkpointStore`) writes a command's `process` and `read_out` states only, the phases a resume cannot repeat, and its terminal state after the tool status that carries it, without the output the status already has, and syncs the file in groups (below) | The conversation. The runner replays it on resume. |
| `sessions/operations/<id>/<op>/out`, `err` | the runner | Full output of each background command | Tool output |
| `sessions/<id>.checkpoint.json` | the embedded engine | A validated projection through a durable compaction cursor | Speeds up request reconstruction. The log remains authoritative. See [checkpoint replay](../../internal/engine/README.md#resuming-a-compacted-session) |
| `sessions/<id>.lock` | uagent | An advisory lock while a run is live | Keeps one runner per session |
| `runs/<run-id>/request.json` | uagent | The request sent to the runner | Run record |
| `runs/<run-id>/events.jsonl` | uagent | The runner’s stdout as recorded, subject to explicit usage cleanup below | Run record; the harness rebuilds transcripts from these |
| `runs/<run-id>/summary.json` | uagent | Status (`running` until the run ends), settings, statistics, answer | Run record; history lists read these |
| `runs/<run-id>/stderr.log` | uagent | The runner's stderr | Diagnostics |
| `sessions/<id>.uah.json` | uah | Where the session started, recorded as `tui`, `run`, `review` or `subagent` with its `parent` | Shows `uah review` parents under Reviews, hides `uah exec` sessions and subagents from the picker, and puts subagents under their parent in `uah sessions` |
| `sessions/<id>.agent.json` | uah (subagents) | A subagent's nickname, role, and spawn overrides | `resume_agent` restores them; see [subagents](subagents.md) |
| `sessions/<id>.compaction.jsonl` | uah (embedded engine) | One line per compaction: the builder items it covers, their SHA-256, and the summary | Replays compaction on resume; see [compaction](compaction.md) |
| `sessions/<id>.websearch.jsonl` | uah (embedded engine) | One line per hosted web search the runner dropped: the item and the output item it came before | Puts the search back into later requests; see [web search](web-search.md) |
| `sessions/<id>.effortupdates.json` | uah (embedded engine) | When the backend rejected the session's effort updates, and its error | Keeps them off on resume and in forks; see [effort updates](../../internal/engine/README.md#adaptive-effort) |
| `sessions/.uah-fork-v1/` | uah (embedded engine) | Private child ID marker and staged files during a fork | The session log appears last. The next fork recovers an interrupted publication under the directory lock, checking file identity before undoing any sidecar links |
| `sessions/<id>.forktmp` | uah (embedded engine) | A fork's parent's `$TMPDIR`, which its copied prepared context names | The fork's next run tells it its own `$TMPDIR`, then the file is removed; see [context preparation](../../internal/engine/README.md#context-preparation) |
| `uah.db` | uah | SQLite index of runs, messages and summary statistics | Listing, search, activity and resume |
| `cache/picker-v1` | uah | Fingerprints of skipped picker entries | Lets the [interactive picker](../../internal/session/README.md#files-and-history) skip unchanged hidden or empty entries. Deleting the file clears the cache |
| `logs/uah-tui.log` | uah | TUI diagnostics | Diagnostics |
| `history.jsonl` (in the home, also with `--state-dir`) | uah (TUI) | One line per prompt sent, in Codex's format, private (0600) and capped by `[history] max_bytes` | ↑ and ctrl+r recall it; see [prompt history](prompt-history.md) |

**Historical usage cleanup.** [`uah sessions prune --usage-items`](../guide.md#54-list-search-and-delete-sessions) previews the bytes occupied by raw `attribution.items` maps in both logs. Use `--dry-run` to preview without a prompt. A terminal asks before replacing files. Noninteractive use requires `--delete` to write. It preserves sequence numbers, messages, `request_fields.tools` and run totals. [uah-core v0.16.1](https://github.com/viktordanov/uah-core/releases/tag/v0.16.1) omits these maps from new session and event records in both runners. The [cleanup trial](201-usage-prune/verification.md) covers existing logs. Readers that use byte offsets must validate their file before reuse.

### Checkpoint resume

After compaction the engine keeps the original session log and saves a [checkpoint](../../internal/engine/README.md#resuming-a-compacted-session) beside it. Reopening verifies the covered bytes and decodes the newer records. A rewind or a missing, stale or damaged checkpoint triggers full replay. Verification still reads the covered bytes, so a longer log can still take more time.

A fork publishes its session log last. A retry reconciles any interrupted writes under a directory lock. A child that needs the original tool history keeps a full log.

On 13 December 2026, five pairs of trials alternated between keeping and hiding the checkpoint on the same synthetic session. Each run used 10,002 records. A separate pair sent identical first requests with 226 input items.

| Median from full replay to checkpoint resume | Submit to first request | First-turn allocations |
| --- | ---: | ---: |
| Local libraries (`1eafc6cc`) | 237.87 → 43.60 ms | 194.66 → 11.28 MiB |
| uah-core v0.12.0 and uagent v0.10.0 (`1eafedcf`) | 213.78 → 40.93 ms | 189.60 → 11.25 MiB |

Both runs beat the 50 MiB allocation target and missed the 40 ms time target. Each row used a fresh history. Compare the two paths within a row.

### Syncing the session file

The runner's `localfile` store opens the session file, appends a record, and syncs it (`F_FULLFSYNC` on macOS) for each record: about 2 to 3 ms each, 51 times in a turn of six commands and a patch. uah's embedded engine writes the run's records itself (`logStore`, `internal/engine/embedded/sessionlog.go`). The lines are byte for byte the ones `localfile` writes, and reads still go to `localfile`. The next reader can see complete records as soon as the engine writes them. A crash of uah can leave a partial last line, but loses no record: the kernel already holds every write. The engine groups syncs around the following recovery boundaries.

On macOS a sync is a write barrier (`F_BARRIERFSYNC`, about 0.2 ms), not a full flush of the drive's cache (`F_FULLFSYNC`, about 4 ms). The drive writes everything before a barrier ahead of anything after it. A power loss or kernel panic can therefore lose the last records, including some before the last sync, but it keeps a prefix of the file. No record or effect written after a sync survives without the records before it. A call's effects can land on another drive, which a barrier does not order, so the `Ready` sync before dispatch stays a full flush (`F_FULLFSYNC`): one per batch of calls. A surviving change therefore implies its `Ready` record. The owner chose this on 2026-12-18: losing the last tool calls of a run on a power loss is acceptable. On Linux a sync is still `fsync`. uah-core's shell operations follow the same rule for their capture files: the directory and files are synced with a barrier when created, and both captures again at exit, before `read_out` is written. In the [P20 baseline](P20-baseline/README.md), four interleaved rounds against `1eaf4c03` measured a one-command turn with `/bin/sh` at 83.6 → 57.5 ms and an eight-command turn at 221.2 → 76.0 ms.

| Record | Synced | Why |
| --- | --- | --- |
| Initial `Ready` status of a shell or remote job | Before dispatch, with a full flush on macOS | The coordinator records the batch first. The first call syncs the journal for the batch. A sync error prevents dispatch. The call's effects can land on another drive, such as a workspace on an external disk, which a barrier would not order |
| A nonterminal operation state | Before the save returns | A command records `process`, its process group and leader start, then `read_out` with its exit code. Recovery can stop the matching group or read captured output |
| A final tool status for a non-command operation | Before the save returns | Keeps its result so an interrupted call can finish without repeating a patch, MCP call or agent action |
| Every model response | Before observers see it, with a full flush on macOS for a response with calls when PreToolUse or PermissionRequest hooks are configured | Ends the turn or identifies calls whose hooks may run before the first status. A hook's effects can land on another drive |
| Other inputs, turns, statuses and terminal states | At the next sync or within 100 ms | A command that has reached `read_out` already has its exit code on disk |
| Everything | When the run ends | |

An unfinished shell or remote job may have taken effect before its first update reached the journal. Both checkpoint and full replay treat an ambiguous `Ready` record as an unknown outcome. This can skip a call that never actually started. Recovery keeps a completed result, a saved goal or question reply, and any command output available after `read_out`. A patch that was awaiting its result may already have changed files. Inspect them before retrying.

A tool hook, grant or interactive decision may already have taken effect when no status exists for a saved call. On resume the engine returns an unknown outcome for each such call without translating it again. A new model response can request a fresh call. This requires a surviving response record. An old journal that lost the response itself cannot identify these calls.

One sync covers earlier writes. The original grouping change reduced a six-command and one-patch turn from 51 syncs to 21, before the response and dispatch checks. `TestLogStore_WritesAsLocalfile` compares the files byte for byte. `TestEmbedded_ResumesAfterACrashAtEachRecord` reopens a one-command journal cut at each record, since a barrier can leave any prefix. A cut between a call's terminal status and its operation record leaves a process group that looks live to the harness. Only a system failure leaves that cut, and after a restart the harness signals no recorded group whose leader has changed. The recovery tests also cut it before the first status, after that status, after success and across rewind. They use a disposable counter to detect a repeated command.

There is no database. Listing sessions reads every `summary.json` and the first `request.json` of each session: the cost grows with the number of runs, and there is no search.

## How other harnesses store state

| | Conversation | Metadata and listing | Notes |
| --- | --- | --- | --- |
| Codex | JSONL "rollout" files under `~/.codex/sessions/YYYY/MM/DD/` | A SQLite state database, plus `history.jsonl` for prompts | Files are the transcript; the database makes listing, naming, and archiving fast |
| Claude Code | JSONL files under `~/.claude/projects/<cwd with non-alphanumerics replaced by ->/` | None; the directory name scopes by project | Files are deleted after 30 days by default |
| The terminal host | The agents' own files | SQLite for its own sessions (ID, tool, path, model, effort, process IDs) | Re-reads transcripts from the agents' files; stores no transcript itself |

## What the harness needs to read

| Need | How often | Today |
| --- | --- | --- |
| Sessions of the current directory, newest first (`uah resume`, the picker, `--last`) | Every start | Reads every run's summary |
| Search sessions by prompt or answer text | Planned | Not possible |
| Hide scripted sessions from the picker, as Codex does by default | Planned | Not recorded anywhere |
| Names, pins, or archived sessions | Later | Not recorded anywhere |
| One session's transcript | On resume | Reads that session's `events.jsonl` files: fine |
| Totals across sessions (tokens, time) | Occasional | Reads every summary |

## Options

| Option | For | Against |
| --- | --- | --- |
| A. Files only, as today | Nothing new; `uagent` and `uah` share everything; easy to inspect and back up | Listing is O(runs); no search; new metadata needs new files |
| B. SQLite as the source of truth | Fast queries and search | The runner writes files regardless, so there would be two truths; `uagent` would need the database too; a corrupt database loses history |
| C. Files as the source of truth, SQLite as a rebuildable index | Fast listing and search; losing the database only costs a rebuild; `uagent` stays file-only; matches Codex | An index to keep in step; a rebuild path to test |

## Decision

Recommended: **C**. The runner's session files and uagent's run records stay authoritative. uah adds `<state>/uah.db`, an index it can delete and rebuild at any time.

Two rules keep the index honest:

1. Nothing lives only in the database. Metadata the files do not carry today (whether a session was interactive, a user-given name, archived) goes into a small sidecar file, `sessions/<id>.uah.json`, and the index copies it.
2. The index notices runs that `uagent` or another `uah` wrote without it. On start, uah lists `runs/` (names only, which is cheap) and reads just the runs it has not indexed or whose `summary.json` changed since.

## Design of the index

The TUI snapshots the ordered run paths and summary statistics in one query when resuming an indexed session. Schema version 3 adds turns, tool calls, peak parallelism, tool busy time and overlap with the model. The first open rebuilds an older index once from the source files. Its in-memory cursor uses those paths to read event files in pages of 32 runs. A new run cannot shift this cursor. The database can close as soon as the first page returns. The [TUI design](tui.md#scrolling-back) describes how scrolling and search use these pages.

- **Driver:** `modernc.org/sqlite`, pure Go, so builds need no cgo. WAL mode, so several `uah` processes can read while one writes.
- **Tables:**

```sql
CREATE TABLE sessions (
  id              TEXT PRIMARY KEY,
  workspace       TEXT NOT NULL,   -- as recorded
  workspace_key   TEXT NOT NULL,   -- normalized: absolute, cleaned, symlinks resolved (the Codex match)
  provider        TEXT, model TEXT, effort TEXT,
  title           TEXT,            -- the sidecar name, else the first prompt
  interactive     INTEGER,         -- from the sidecar; NULL when unknown (uagent runs)
  archived        INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER, last_activity INTEGER,
  status          TEXT, runs INTEGER, input_tokens INTEGER, output_tokens INTEGER
);
CREATE INDEX sessions_by_dir ON sessions(workspace_key, last_activity DESC);

CREATE TABLE runs (
  run_id      TEXT PRIMARY KEY,
  session_id  TEXT NOT NULL REFERENCES sessions(id),
  started_at  INTEGER, wall_ms INTEGER, status TEXT, complete INTEGER,
  input_tokens INTEGER, output_tokens INTEGER,
  summary_mtime INTEGER, summary_size INTEGER   -- change detection
);

CREATE VIRTUAL TABLE messages USING fts5(session_id UNINDEXED, run_id UNINDEXED, role, text);
```

- **Writes:** the session updates the index when a run starts and when it ends. Everything else is reconciliation from files.
- **Commands:** `uah index rebuild` drops and rebuilds the database; `uah sessions --search <text>` uses the full-text table.
- **Package:** `internal/store` with `Index` (open, reconcile, query) and `Sidecar` (read and write `sessions/<id>.uah.json` atomically: write a temporary file, fsync, rename).

## When to build it

The file scan is fast enough for hundreds of runs. Build the index when any of these arrive: search, hiding scripted sessions from the picker, session names, or listing that feels slow.
The sidecar can come first and alone, because the interactive flag is needed to match Codex's default of hiding scripted sessions.
