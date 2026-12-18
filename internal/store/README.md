<!-- memoria:section id="overview" files="store.go query.go" -->
# Session index

The store is a SQLite index of uagent's run records at `<state>/uah.db`. It makes session listing, full-text search, and activity counts fast without rereading every run summary. It can be deleted at any time; the next open rebuilds it from the files.

<!-- memoria:export id="summary" -->
A rebuildable SQLite index of the run records makes session listing, full-text search, and activity counts fast. The files stay the source of truth: the index reconciles against them on every open, and listing falls back to a file scan when the index cannot be used.
<!-- /memoria:export -->

The [state storage record](../../docs/design/state.md) explains why the files stay authoritative and how the index differs from the first design.
<!-- /memoria:section -->

<!-- memoria:section id="index" files="store.go query.go copy.go" -->
## How it works

1. `Open` uses WAL mode so several uah processes can share `uah.db`. A schema version change rebuilds the tables. On an existing version 3 database, `Open` adds `runs_by_stamp` in place once. It covers the run ID, summary modification time and size, so reading all the stamps skips the longer prompt and token fields.
2. `Reconcile` lists `runs/` and compares each `summary.json`'s modification time and size with the indexed values. An in-place rewrite can leave both directory timestamps unchanged, so each summary still needs a check. `Reconcile` opens `runs/` once and checks each summary relative to it. Only changed runs need sorting and reading. Missing runs lose their rows. An unchanged scan skips the write transaction. If `Reconcile` cannot read or decode a changed summary, it keeps the previous row and retries on the next open. An SQL error rolls back the transaction. It groups up to 128 changes at a time, flushing earlier when the summaries and prompts reach 1 MiB. The run IDs in the full-text table have no index, so one delete per group saves a scan per changed run. Groups of entirely new runs skip the scan. The delete from `runs` takes the write lock before SQLite prepares the inserts so a competing writer gets the usual timeout.
3. Each `runs` row records settings, status, timing, usage and the prompt. `session.SummaryStats` restores the fields omitted by `stream.SummaryFromDTO`. Schema version 2 added tokens. Version 3 adds turns, tool calls, peak parallelism, tool busy time and overlap with the model. The first open after the upgrade rebuilds older indexes from the run files once. It leaves the original files unchanged. The prompt and the answer also go into the `messages` FTS5 table.
4. Listing and search read `runs_by_session` in session and start order. This avoids a temporary sort. Each `session.Info` gets the earliest prompt, latest settings and status, total tokens and latest end time. For tied starts, insertion order decides which run supplies the prompt (last) and settings (first). `ApplySidecars` adds the source, parent, review title, name (`/rename`), saved settings, `last_sequence` and `last_activity`. The list then sorts with `session.ByActivity`: most recent activity first, and the lowest session ID first among equal times, as in the file fallback and the picker.

| Function | Used by |
| --- | --- |
| `List` | `uah sessions`, `--last` and shell completion. A full listing waits up to 50 ms for a busy SQLite lock before falling back to the files. Scanning the files takes additional time |
| `Picker` | The interactive session picker uses the same full-list timeout. It groups runs before [checking which sidecars to read](../session/README.md#files-and-history). If the index is unavailable, the picker reads the files directly |
| `ListPrefix` | `uah resume <id>` and other ID lookups. A nonempty prefix keeps the usual five-second SQLite lock timeout. The query selects matching runs before reading sidecars. It treats the prefix literally, including case and punctuation. The file scan applies the same filter |
| `Recent` | Resuming the TUI. A single query snapshots run order and usage. The cursor keeps cumulative counters for deferred runs. After each page `OlderStats` covers only completed runs still deferred, even when the reader skipped missing summaries. Only the newest 32 runs supply the opening transcript. If they cannot establish context usage, the meter checks older summaries and reads candidate events one at a time. The cursor holds no database connection. A saved rewind or unavailable index uses full replay |
| `Load` | An agent view and `uah sessions show`. Reads the session's own summaries and events in start order. Falls back to the file scan |
| `CacheStats` | The TUI's `/status` and `/usage` prompt cache stats. Takes the session's runs from the index, as `Load` does, and reads them through the TUI's `session.CacheReader`, which reads again only the runs whose files changed since the last ask. Falls back to the file scan |
| `SearchIn` | `uah sessions --search`. Each word is quoted, so user text is never FTS syntax |
| `ActivityIn` | `/status`'s 12-week heatmap |
| `TokensIn` | `uah stats`: every run's start, model, workspace, and tokens, oldest first |
| `ForgetIn` | `uah sessions rm` removes rows and matching full-text messages in groups of up to 128 session IDs within one transaction |

`CopyIndex` copies an index into another state directory for the one-time move to `~/.uah` (`internal/home/migrate`). SQLite writes a consistent snapshot with `VACUUM INTO`, so another uah may hold it open; the old directory is only read (opened immutable when no WAL exists, so no `-wal` or `-shm` file appears next to it). The copy's `dir` column is repointed at the new `runs/`.

`Reconcile` and `Forget` maintain the indexed runs. Runs written by `uagent` or another uah process appear on the next open. `TestIndexMatchesTheFiles` requires the index and the file scan to return the same sessions, and `TestLoadMatchesTheScan` the same runs of one session; `BenchmarkLoadSession` compares the two on 2,000 runs. `TestCacheStatsMatchesALoad` requires `CacheStats` to match the accounting of a full `Load`, the first time and again, with a compaction and a rewind, and after a run's events or `stderr.log` change or a run goes; `BenchmarkCacheStats` compares the two on 100 runs of 10 turns. `BenchmarkRebuildIndex` times a cold open at the same size. `BenchmarkReconcileChanges` compares unchanged opens with one or 100 restamped runs. `BenchmarkLongPrompts` separates reconciliation from listing on 2,000 runs with 9 KiB prompts. `TestStampIndexUpgradeAndRewrite` covers upgrades and same-size edits. `TestSessionListingTiedStarts` checks ties across listing, prefix lookup and search. `TestReconcileMixedChanges` covers replacements, missing files, partial writes and deletion across batches. `BenchmarkResumeLibrary` measures the picker and a single ID lookup with an up-to-date index, empty launches and reviews. `TestReconcileReplacesSearchText` checks that changed and deleted runs leave no stale search results. `TestRecentSummaryStatsRebuildAndFileFallback` checks the one-time rebuild, read-only source files and the full replay fallback.
<!-- /memoria:section -->
