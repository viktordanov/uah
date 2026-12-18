// Package store keeps a rebuildable SQLite index of the run records in the
// state directory, so listing, searching, and activity do not reread every
// summary (docs/design/state.md). The files stay the source of truth: the
// index is reconciled against them on open, and deleting it costs only a
// rebuild.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"
	"golang.org/x/sys/unix"

	_ "modernc.org/sqlite" // the pure-Go SQLite driver

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
)

// schemaVersion changes when the tables or what goes in them do; an index
// with another version is rebuilt. Version 3 adds the session counters
// needed before the TUI decodes older runs. Version 2 added tokens.
const schemaVersion = "3"

const schema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS runs (
	run_id        TEXT PRIMARY KEY,
	session_id    TEXT NOT NULL,
	dir           TEXT NOT NULL,
	started_ns    INTEGER NOT NULL,
	wall_ns       INTEGER NOT NULL,
	status        TEXT NOT NULL,
	provider      TEXT NOT NULL,
	model         TEXT NOT NULL,
	effort        TEXT NOT NULL,
	workspace     TEXT NOT NULL,
	prompt        TEXT NOT NULL,
	tokens        TEXT NOT NULL,
	turns         INTEGER NOT NULL,
	tool_calls    INTEGER NOT NULL,
	max_parallel  INTEGER NOT NULL,
	overlap_ns    INTEGER NOT NULL,
	tool_busy_ns  INTEGER NOT NULL,
	summary_mtime INTEGER NOT NULL,
	summary_size  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS runs_by_session ON runs (session_id, started_ns);
CREATE VIRTUAL TABLE IF NOT EXISTS messages USING fts5 (session_id UNINDEXED, run_id UNINDEXED, text);
`

// Index is an open index. It is safe for one goroutine; several processes
// can share the file.
type Index struct {
	db       *sql.DB
	stateDir string
}

// Open opens (or creates) the index in stateDir and reconciles it with the
// run records.
func Open(ctx context.Context, stateDir string) (*Index, error) {
	return openIndex(ctx, stateDir, indexWait)
}

const indexWait = 5 * time.Second

func openIndex(ctx context.Context, stateDir string, wait time.Duration) (*Index, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to create the state dir: %w", err)
	}
	dsn := "file:" + filepath.Join(stateDir, dbFile) + fmt.Sprintf("?_pragma=journal_mode(WAL)&_pragma=busy_timeout(%d)&_pragma=synchronous(NORMAL)", wait.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open the index: %w", err)
	}
	ix := &Index{db: db, stateDir: stateDir}
	if err := ix.migrate(ctx); err != nil {
		_ = db.Close()

		return nil, err
	}
	// Add the covering index to existing v3 databases without rebuilding them.
	// Reconciliation can then read the stamps without fetching long prompts.
	if _, err := db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS runs_by_stamp ON runs (run_id, summary_mtime, summary_size)`); err != nil {
		_ = db.Close()

		return nil, fmt.Errorf("failed to index summary stamps: %w", err)
	}
	if err := ix.Reconcile(ctx); err != nil {
		_ = db.Close()

		return nil, err
	}

	return ix, nil
}

// Close closes the index.
func (ix *Index) Close() error { return ix.db.Close() }

// migrate creates the tables, dropping an index of another schema version.
func (ix *Index) migrate(ctx context.Context) error {
	var version string
	err := ix.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema'`).Scan(&version)
	if err == nil && version == schemaVersion {
		return nil
	}
	for _, table := range []string{"meta", "runs", "messages"} {
		if _, err := ix.db.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return fmt.Errorf("failed to reset the index: %w", err)
		}
	}
	if _, err := ix.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("failed to create the index: %w", err)
	}
	if _, err := ix.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES ('schema', ?)`, schemaVersion); err != nil {
		return fmt.Errorf("failed to record the index version: %w", err)
	}

	return nil
}

// Reconcile brings the index in line with the run records: it lists the run
// directories (names and summary stats only) and reads just the runs that
// are new or whose summary changed, then drops runs that are gone.
func (ix *Index) Reconcile(ctx context.Context) error {
	known, err := ix.knownRuns(ctx)
	if err != nil {
		return err
	}
	runsDir := filepath.Join(ix.stateDir, "runs")
	changed, err := changedRuns(ctx, runsDir, known)
	if err != nil {
		return err
	}
	if len(changed) == 0 && len(known) == 0 {
		return ctx.Err()
	}
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to update the index: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	batch := runBatch{tx: tx}
	if err := batch.reconcile(ctx, runsDir, changed, known); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to update the index: %w", err)
	}

	return nil
}

type changedRun struct {
	id    string
	stamp stat
}

// changedRuns removes present runs from known, leaving only deletions.
// Check each summary, since an in-place edit can leave directory times unchanged.
func changedRuns(ctx context.Context, runsDir string, known map[string]stat) ([]changedRun, error) {
	dir, err := os.Open(runsDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to open runs: %w", err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("failed to list runs: %w", err)
	}
	var changed []changedRun
	fd := int(dir.Fd())
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() {
			continue
		}
		id := e.Name()
		var st unix.Stat_t
		if err := unix.Fstatat(fd, id+"/"+harness.SummaryFile, &st, 0); err != nil {
			continue // not a run record yet
		}
		previous, found := known[id]
		delete(known, id)
		stamp := stat{st.Mtim.Nano(), st.Size}
		if !found || previous != stamp {
			changed = append(changed, changedRun{id, stamp})
		}
	}
	// Preserve lexical insertion order for tied start times.
	slices.SortFunc(changed, func(a, b changedRun) int { return strings.Compare(a.id, b.id) })

	return changed, nil
}

func (b *runBatch) reconcile(ctx context.Context, runsDir string, changed []changedRun, known map[string]stat) error {
	for _, run := range changed {
		if err := b.indexRun(ctx, filepath.Join(runsDir, run.id), run.stamp); err != nil {
			return err // a database failure must roll back the entire update
		}
	}
	for runID := range known {
		if err := b.add(ctx, runChange{id: runID}); err != nil {
			return err
		}
	}

	return b.flush(ctx)
}

type stat struct {
	mtime, size int64
}

func (ix *Index) knownRuns(ctx context.Context) (map[string]stat, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT run_id, summary_mtime, summary_size FROM runs`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the index: %w", err)
	}
	defer rows.Close()
	known := map[string]stat{}
	var id string
	var s stat
	for rows.Next() {
		if err := rows.Scan(&id, &s.mtime, &s.size); err != nil {
			return nil, fmt.Errorf("failed to read the index: %w", err)
		}
		known[id] = s
	}

	return known, rows.Err()
}

const batchSize = 128

// runBatch groups changes so the unindexed messages.run_id column is scanned
// once per batch. Only successfully decoded summaries replace previous rows.
type runBatch struct {
	tx      *sql.Tx
	changes []runChange
	bytes   int
}

type runChange struct {
	id, session, prompt, answer string
	row                         []any // nil for a deleted run
}

func (b *runBatch) add(ctx context.Context, change runChange) error {
	b.changes = append(b.changes, change)
	// Bound the SQL parameter count and the text kept between writes.
	if len(b.changes) >= batchSize || b.bytes >= 1<<20 {
		return b.flush(ctx)
	}

	return nil
}

// indexRun queues one run's summary and request.
func (b *runBatch) indexRun(ctx context.Context, dir string, stamp stat) error {
	data, err := os.ReadFile(filepath.Join(dir, harness.SummaryFile))
	if err != nil {
		return nil // the file is in flight, keep its previous row until the next open
	}
	var dto stream.SummaryDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return nil // a half-written summary is read again next time
	}
	r := stream.SummaryFromDTO(dto)
	req := r.Request
	if saved, err := harness.LoadRequest(dir); err == nil {
		req.Prompt, req.Messages = saved.Prompt, saved.Messages
	}
	stats := session.SummaryStats(dto)
	tokens, err := json.Marshal(stats.Tokens)
	if err != nil {
		return fmt.Errorf("failed to encode tokens: %w", err)
	}
	runID := filepath.Base(dir)
	prompt := promptText(req)
	row := []any{
		runID, req.SessionID, dir, r.StartedAt.UnixNano(), int64(r.Wall), string(r.Status),
		req.Provider, req.Model, req.Effort, req.Workspace, prompt, string(tokens),
		stats.Turns, stats.ToolCalls, stats.MaxParallelTools, int64(stats.ToolModelOverlap), int64(stats.ToolBusyTime),
		stamp.mtime, stamp.size,
	}

	b.bytes += len(data) + len(prompt)

	return b.add(ctx, runChange{id: runID, session: req.SessionID, prompt: prompt, answer: r.Answer, row: row})
}

func (b *runBatch) flush(ctx context.Context) error {
	if len(b.changes) == 0 {
		return nil
	}
	ids := make([]any, len(b.changes))
	for i, run := range b.changes {
		ids[i] = run.id
	}
	if err := deleteRows(ctx, b.tx, "run_id", ids); err != nil {
		return err
	}
	// The delete must acquire the write lock first. Preparing the FTS
	// statement can open a read transaction, making SQLite return busy
	// without waiting when the reader tries to become a writer.
	runs, err := b.tx.PrepareContext(ctx, `INSERT INTO runs VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("failed to prepare run insertion: %w", err)
	}
	defer runs.Close()
	messages, err := b.tx.PrepareContext(ctx, `INSERT INTO messages (session_id, run_id, text) VALUES (?, ?, ?)`)
	if err != nil {
		return fmt.Errorf("failed to prepare message insertion: %w", err)
	}
	defer messages.Close()
	for _, run := range b.changes {
		if run.row == nil {
			continue
		}
		if _, err := runs.ExecContext(ctx, run.row...); err != nil {
			return fmt.Errorf("failed to index run %s: %w", run.id, err)
		}
		for _, text := range []string{run.prompt, run.answer} {
			if strings.TrimSpace(text) == "" {
				continue
			}
			if _, err := messages.ExecContext(ctx, run.session, run.id, text); err != nil {
				return fmt.Errorf("failed to index run %s text: %w", run.id, err)
			}
		}
	}
	clear(b.changes)
	b.changes, b.bytes = b.changes[:0], 0

	return nil
}

// deleteRows filters by the caller's column (run_id or session_id).
// Bind every ID, including those from imported sessions.
func deleteRows(ctx context.Context, tx *sql.Tx, column string, ids []any) error {
	where := " WHERE " + column + " IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
	deleted, err := tx.ExecContext(ctx, "DELETE FROM runs"+where, ids...)
	if err != nil {
		return fmt.Errorf("failed to remove the indexed runs: %w", err)
	}
	n, err := deleted.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to count removed runs: %w", err)
	}
	// A batch of entirely new runs needs no full-text scan. Forget
	// always removes all messages belonging to the selected sessions.
	if n == 0 && column == "run_id" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM messages"+where, ids...); err != nil {
		return fmt.Errorf("failed to remove the indexed messages: %w", err)
	}

	return nil
}

// promptText is the run's prompt, or its messages joined, as session
// listings show them.
func promptText(req core.Request) string {
	if req.Prompt != "" {
		return req.Prompt
	}
	texts := make([]string, 0, len(req.Messages))
	for _, m := range req.Messages {
		texts = append(texts, images.Display(m.Text)) // pasted images show as their placeholders
	}

	return strings.Join(texts, "\n")
}
