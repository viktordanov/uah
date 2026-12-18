package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/usage/cachestats"
)

const (
	listingWait = 50 * time.Millisecond
	sessionRows = `SELECT session_id, started_ns, wall_ns, status, provider, model, effort, workspace, prompt, tokens FROM runs`
	// Use runs_by_session in its natural order. The row ID breaks ties in insertion order.
	sessionOrder = ` ORDER BY session_id, started_ns, rowid`
)

// Sessions lists the indexed sessions, most recently active first, as
// session.Sessions does from the files.
func (ix *Index) Sessions(ctx context.Context) ([]session.Info, error) {
	return ix.sessions(ctx, sessionRows+sessionOrder)
}

// Search lists the sessions whose prompts or answers match query (SQLite
// full-text syntax; plain words match all of them), most recent first.
func (ix *Index) Search(ctx context.Context, query string) ([]session.Info, error) {
	return ix.sessions(ctx, sessionRows+` WHERE session_id IN (SELECT session_id FROM messages WHERE messages MATCH ?)`+sessionOrder, ftsQuery(query))
}

// Activity counts runs per local day for the last days days, keyed by the
// day's date (YYYY-MM-DD).
func (ix *Index) Activity(ctx context.Context, now time.Time, days int) (map[string]int, error) {
	since := now.AddDate(0, 0, -days).UnixNano()
	rows, err := ix.db.QueryContext(ctx, `SELECT started_ns FROM runs WHERE started_ns >= ?`, since)
	if err != nil {
		return nil, fmt.Errorf("failed to read activity: %w", err)
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var ns int64
		if err := rows.Scan(&ns); err != nil {
			return nil, fmt.Errorf("failed to read activity: %w", err)
		}
		counts[time.Unix(0, ns).In(now.Location()).Format(time.DateOnly)]++
	}

	return counts, rows.Err()
}

// RunTokens is one run's tokens, with when it started and what ran it.
type RunTokens struct {
	Session, Provider, Model, Workspace string
	Started                             time.Time
	Tokens                              core.Tokens
}

// Tokens lists every indexed run's tokens, oldest first: a finished run's,
// since a run's tokens are indexed from its summary.
func (ix *Index) Tokens(ctx context.Context) ([]RunTokens, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT session_id, started_ns, provider, model, workspace, tokens FROM runs ORDER BY started_ns`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the runs' tokens: %w", err)
	}
	defer rows.Close()
	var out []RunTokens
	for rows.Next() {
		var (
			r      RunTokens
			ns     int64
			tokens string
		)
		if err := rows.Scan(&r.Session, &ns, &r.Provider, &r.Model, &r.Workspace, &tokens); err != nil {
			return nil, fmt.Errorf("failed to read the runs' tokens: %w", err)
		}
		r.Started = time.Unix(0, ns)
		_ = json.Unmarshal([]byte(tokens), &r.Tokens) // a run without a total counts as none
		out = append(out, r)
	}

	return out, rows.Err()
}

// TokensIn is Tokens for a state directory.
func TokensIn(ctx context.Context, stateDir string) ([]RunTokens, error) {
	ix, err := Open(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	defer ix.Close()

	return ix.Tokens(ctx)
}

func (ix *Index) sessions(ctx context.Context, query string, args ...any) ([]session.Info, error) {
	infos, err := ix.runSessions(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	session.ApplySidecars(filepath.Join(ix.stateDir, "sessions"), infos)
	slices.SortFunc(infos, session.ByActivity)

	return infos, nil
}

// Picker lists interactive sessions for display only. Resolving a selection
// uses the normal lookup and checks current session policy.
func Picker(ctx context.Context, stateDir string) ([]session.Info, error) {
	ix, err := openIndex(ctx, stateDir, listingWait)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		infos, err := session.Sessions(stateDir)
		if err != nil {
			return nil, err
		}

		return session.PickerSessions(stateDir, infos)
	}
	defer ix.Close()
	infos, err := ix.runSessions(ctx, sessionRows+sessionOrder)
	if err != nil {
		return nil, err
	}

	return session.PickerFromRuns(stateDir, infos)
}

// runSessions folds indexed runs before consulting sidecars.
func (ix *Index) runSessions(ctx context.Context, query string, args ...any) ([]session.Info, error) {
	rows, err := ix.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to read sessions: %w", err)
	}
	defer rows.Close()
	var infos []session.Info
	var r row
	for rows.Next() {
		previousStart := r.started
		if err := rows.Scan(&r.session, &r.started, &r.wall, &r.status, &r.provider, &r.model, &r.effort, &r.workspace, &r.prompt, &r.tokens); err != nil {
			return nil, fmt.Errorf("failed to read sessions: %w", err)
		}
		if len(infos) == 0 || infos[len(infos)-1].ID != r.session {
			infos = append(infos, session.Info{ID: r.session, Started: time.Unix(0, r.started)})
		}
		r.fold(&infos[len(infos)-1], previousStart)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read sessions: %w", err)
	}

	return infos, nil
}

type row struct {
	session, status, provider, model, effort, workspace, prompt, tokens string
	started, wall                                                       int64
}

// fold reads the existing session index oldest first. On tied starts
// the last row supplies the first prompt and the first row the settings.
func (r row) fold(in *session.Info, previousStart int64) {
	started := time.Unix(0, r.started)
	if in.Started.Equal(started) {
		in.FirstPrompt = r.prompt
	}
	if in.Runs == 0 || r.started != previousStart {
		in.Status = core.Status(r.status)
		in.Provider, in.Model, in.Effort, in.Workspace = r.provider, r.model, r.effort, r.workspace
	}
	in.Runs++
	var t core.Tokens
	if json.Unmarshal([]byte(r.tokens), &t) == nil {
		in.Tokens = in.Tokens.Add(t)
	}
	if end := started.Add(time.Duration(r.wall)); end.After(in.LastActivity) {
		in.LastActivity = end
	}
}

// ftsQuery quotes each word, so user text is never FTS syntax.
func ftsQuery(q string) string {
	words := strings.Fields(q)
	for i, w := range words {
		words[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}

	return strings.Join(words, " ")
}

// List is Sessions for a state directory: it opens the index, reconciles
// it, lists, and closes it. When the index cannot be used it scans the files
// instead, so listing never depends on the index.
func List(ctx context.Context, stateDir string) ([]session.Info, error) {
	return ListPrefix(ctx, stateDir, "")
}

// ListPrefix lists sessions with runs whose ID starts with a literal prefix.
// GLOB is case sensitive and can use runs_by_session for a fixed prefix.
func ListPrefix(ctx context.Context, stateDir, prefix string) ([]session.Info, error) {
	wait := indexWait
	if prefix == "" {
		// If another process is still writing, a full listing can use the files
		// without waiting for the writer to finish. A targeted query normally
		// costs much less than scanning every file, so keep its usual timeout.
		wait = listingWait
	}
	ix, err := openIndex(ctx, stateDir, wait)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		infos, err := session.Sessions(stateDir)
		return slices.DeleteFunc(infos, func(in session.Info) bool { return !strings.HasPrefix(in.ID, prefix) }), err
	}
	defer ix.Close()
	if prefix == "" {
		return ix.Sessions(ctx)
	}
	// Imported IDs may contain pattern characters. Treat them literally.
	if strings.ContainsAny(prefix, "*?[\x00") {
		return ix.sessions(ctx, sessionRows+` WHERE instr(session_id, ?) = 1`+sessionOrder, prefix)
	}

	return ix.sessions(ctx, sessionRows+` WHERE session_id GLOB ?`+sessionOrder, prefix+"*")
}

// Load is session.Load with the session's runs from the index, so loading
// one session reads only its own run records. When the index cannot be
// used it scans the files instead.
func Load(ctx context.Context, stateDir, id string) ([]session.LoadedRun, error) {
	ix, err := Open(ctx, stateDir)
	if err != nil {
		return session.LoadContext(ctx, stateDir, id)
	}
	defer ix.Close()
	dirs, err := ix.runDirs(ctx, id)
	if err != nil {
		return session.LoadContext(ctx, stateDir, id)
	}

	return session.LoadRunsContext(ctx, stateDir, id, dirs)
}

// CacheStats is the prompt cache accounting of the session id, with its
// runs from the index and what r kept of them, so asking again reads only
// the runs that changed. When the index cannot be used it loads the
// session from the files, as Load does.
func CacheStats(ctx context.Context, stateDir, id string, r *session.CacheReader) ([]cachestats.Attributed, error) {
	ix, err := Open(ctx, stateDir)
	if err == nil {
		defer ix.Close()
		var dirs []string
		if dirs, err = ix.runDirs(ctx, id); err == nil {
			requests, err := r.Requests(ctx, stateDir, id, dirs)
			if err != nil {
				return nil, err
			}

			return cachestats.Attribute(requests, cachestats.TTL), nil
		}
	}
	runs, err := session.LoadContext(ctx, stateDir, id)
	if err != nil {
		return nil, err
	}

	return cachestats.Attribute(session.CacheRequests(runs), cachestats.TTL), nil
}

// runDirs are the session's run directories in start order.
func (ix *Index) runDirs(ctx context.Context, id string) ([]string, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT run_id FROM runs WHERE session_id = ? ORDER BY started_ns, run_id`, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read the index: %w", err)
	}
	defer rows.Close()
	var dirs []string
	for rows.Next() {
		var runID string
		if err := rows.Scan(&runID); err != nil {
			return nil, fmt.Errorf("failed to read the index: %w", err)
		}
		dirs = append(dirs, filepath.Join(ix.stateDir, "runs", runID))
	}

	return dirs, rows.Err()
}

// Recent loads the newest run events for the TUI and a cursor for older
// pages. An unavailable index keeps the existing full file-scan fallback.
func Recent(ctx context.Context, stateDir, id string, count int) (session.HistoryPage, error) {
	ix, err := Open(ctx, stateDir)
	if err == nil {
		defer ix.Close()
		dirs, stats, err := ix.historyDirs(ctx, id)
		if err == nil {
			page, err := session.RecentRuns(ctx, stateDir, id, dirs, count)
			if err != nil {
				return page, err
			}
			if err := page.IndexStats(ctx, func(i int) core.Stats { return stats[i].decode() }); err != nil {
				return session.HistoryPage{}, err
			}

			return page, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return session.HistoryPage{}, err
	}
	runs, err := session.LoadContext(ctx, stateDir, id)

	return session.HistoryPage{Runs: runs}, err
}

type historyStats struct {
	tokens                 string
	turns, calls, parallel int
	overlap, busy          time.Duration
}

func (r historyStats) decode() core.Stats {
	if r.tokens == "" {
		return core.Stats{} // running, no final counters
	}
	stats := core.Stats{Turns: r.turns, ToolCalls: r.calls, MaxParallelTools: r.parallel, ToolModelOverlap: r.overlap, ToolBusyTime: r.busy}
	_ = json.Unmarshal([]byte(r.tokens), &stats.Tokens)

	return stats
}

// historyDirs snapshots directories and their encoded totals in the same
// order as runDirs. Keep a slot for running rows, which have no final total.
// The event reader determines the page boundary before any token decoding.
func (ix *Index) historyDirs(ctx context.Context, id string) ([]string, []historyStats, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT run_id, CASE WHEN status = ? THEN '' ELSE tokens END,
		turns, tool_calls, max_parallel, overlap_ns, tool_busy_ns FROM runs WHERE session_id = ? ORDER BY started_ns, run_id`, string(core.StatusRunning), id)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read the index: %w", err)
	}
	defer rows.Close()
	var dirs []string
	var stats []historyStats
	for rows.Next() {
		var runID string
		var r historyStats
		if err := rows.Scan(&runID, &r.tokens, &r.turns, &r.calls, &r.parallel, &r.overlap, &r.busy); err != nil {
			return nil, nil, fmt.Errorf("failed to read the index: %w", err)
		}
		dirs = append(dirs, filepath.Join(ix.stateDir, "runs", runID))
		stats = append(stats, r)
	}

	return dirs, stats, rows.Err()
}

// Forget deletes the index rows of the sessions, after their run records
// were removed (`uah sessions rm`); Reconcile would drop them on the next
// open too.
func (ix *Index) Forget(ctx context.Context, ids []string) error {
	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to update the index: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for group := range slices.Chunk(ids, batchSize) {
		args := make([]any, len(group))
		for i, id := range group {
			args[i] = id
		}
		if err := deleteRows(ctx, tx, "session_id", args); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to update the index: %w", err)
	}

	return nil
}

// ForgetIn is Forget for a state directory.
func ForgetIn(ctx context.Context, stateDir string, ids []string) error {
	ix, err := Open(ctx, stateDir)
	if err != nil {
		return err
	}
	defer ix.Close()

	return ix.Forget(ctx, ids)
}

// SearchIn is Search for a state directory.
func SearchIn(ctx context.Context, stateDir, query string) ([]session.Info, error) {
	ix, err := Open(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	defer ix.Close()

	return ix.Search(ctx, query)
}

// ActivityIn is Activity for a state directory.
func ActivityIn(ctx context.Context, stateDir string, now time.Time, days int) (map[string]int, error) {
	ix, err := Open(ctx, stateDir)
	if err != nil {
		return nil, err
	}
	defer ix.Close()

	return ix.Activity(ctx, now, days)
}
