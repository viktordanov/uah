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

1. `Open` creates `uah.db` in WAL mode, so several uah processes can share it, and drops and recreates the tables when the schema version changed.
2. `Reconcile` lists `runs/` and compares each `summary.json`'s modification time and size with the indexed values. It reads only runs that are new or changed and deletes rows for runs that are gone. If `Reconcile` cannot read or decode a changed summary, it keeps the previous row and retries on the next open. An SQL error rolls back the transaction. It groups up to 128 changes at a time, flushing earlier when the summaries and prompts reach 1 MiB. The run IDs in the full-text table have no index, so one delete per group saves a scan per changed run. Groups of entirely new runs skip the scan. The delete from `runs` takes the write lock before SQLite prepares the inserts so a competing writer gets the usual timeout.
3. Each `runs` row records settings, status, timing, usage and the prompt. `session.SummaryStats` restores the fields omitted by `stream.SummaryFromDTO`. Schema version 2 added tokens. Version 3 adds turns, tool calls, peak parallelism, tool busy time and overlap with the model. The first open after the upgrade rebuilds older indexes from the run files once. It leaves the original files unchanged. The prompt and the answer also go into the `messages` FTS5 table.
4. Queries fold the rows into one `session.Info` per session, the same way `session.Sessions` folds the files, and add what the sidecar records (`ApplySidecar`): the source, the parent, the review title when applicable, the saved settings, and the last item's `last_sequence` and `last_activity`.

| Function | Used by |
| --- | --- |
| `List` | `uah sessions`, `--last` and shell completion. A full listing waits up to 50 ms for a busy SQLite lock before falling back to the files. Scanning the files takes additional time |
| `Picker` | The interactive session picker uses the same full-list timeout. It groups runs before [checking which sidecars to read](../session/README.md#files-and-history). If the index is unavailable, the picker reads the files directly |
| `ListPrefix` | `uah resume <id>` and other ID lookups. A nonempty prefix keeps the usual five-second SQLite lock timeout. The query selects matching runs before reading sidecars. It treats the prefix literally, including case and punctuation. The file scan applies the same filter |
| `Recent` | Resuming the TUI. A single query snapshots run order and usage. The cursor keeps cumulative counters for deferred runs. After each page `OlderStats` covers only completed runs still deferred, even when the reader skipped missing summaries. Only the newest 32 runs supply the opening transcript. If they cannot establish context usage, the meter checks older summaries and reads candidate events one at a time. The cursor holds no database connection. A saved rewind or unavailable index uses full replay |
| `Load` | An agent view, `uah sessions show`, and the TUI's prompt cache stats. Reads the session's own summaries and events in start order. Falls back to the file scan |
| `SearchIn` | `uah sessions --search`. Each word is quoted, so user text is never FTS syntax |
| `ActivityIn` | `/status`'s 12-week heatmap |
| `TokensIn` | `uah stats`: every run's start, model, workspace, and tokens, oldest first |
| `ForgetIn` | `uah sessions rm` removes rows and matching full-text messages in groups of up to 128 session IDs within one transaction |

`CopyIndex` copies an index into another state directory for the one-time move to `~/.uah` (`internal/home/migrate`). SQLite writes a consistent snapshot with `VACUUM INTO`, so another uah may hold it open; the old directory is only read (opened immutable when no WAL exists, so no `-wal` or `-shm` file appears next to it). The copy's `dir` column is repointed at the new `runs/`.

No code writes to the index except `Reconcile` and `Forget`, which only deletes, so runs written by `uagent` or by another uah process appear on the next open. `TestIndexMatchesTheFiles` requires the index and the file scan to return the same sessions, and `TestLoadMatchesTheScan` the same runs of one session; `BenchmarkLoadSession` compares the two on 2,000 runs. `BenchmarkRebuildIndex` times a cold open at the same size. `BenchmarkReconcileChanges` compares unchanged opens with one or 100 restamped runs. `TestReconcileMixedChanges` covers replacements, missing files, partial writes and deletion across batches. `BenchmarkResumeLibrary` measures the picker and a single ID lookup with an up-to-date index, empty launches and reviews. `TestReconcileReplacesSearchText` checks that changed and deleted runs leave no stale search results. `TestRecentSummaryStatsRebuildAndFileFallback` checks the one-time rebuild, read-only source files and the full replay fallback.
<!-- /memoria:section -->
