package session

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// RunStats collects the counters displayed for a session, from either
// completed live runs or summaries of the runs saved before resume.
type RunStats struct {
	Turns, ToolCalls, MaxParallel int
	Tokens                        core.Tokens
	Overlap, ToolBusy             time.Duration

	// ContextHint belongs only to a deferred prefix. It is not a total
	// and Merge deliberately does not combine it with live counters.
	ContextHint int64
	// Prior counts one synthetic run until the imported history appears.
	// Like ContextHint it is not part of the counters combined by Merge.
	Prior bool
}

// Add includes one finished run. Parallelism is a peak across runs.
func (s *RunStats) Add(r core.Stats) {
	s.Merge(RunStats{
		Turns: r.Turns, ToolCalls: r.ToolCalls, MaxParallel: r.MaxParallelTools,
		Tokens: r.Tokens, Overlap: r.ToolModelOverlap, ToolBusy: r.ToolBusyTime,
	})
}

// Merge combines the counters for two disjoint sets of runs.
func (s *RunStats) Merge(other RunStats) {
	s.Turns += other.Turns
	s.ToolCalls += other.ToolCalls
	s.MaxParallel = max(s.MaxParallel, other.MaxParallel)
	s.Tokens = s.Tokens.Add(other.Tokens)
	s.Overlap += other.Overlap
	s.ToolBusy += other.ToolBusy
}

// HistoryPage contains an ordered suffix of a resumed transcript. Older is
// nil at its beginning. OlderStats covers exactly the directories still
// deferred after this page, excluding every summary skipped so far.
type HistoryPage struct {
	Runs       []LoadedRun
	Older      *HistoryCursor
	OlderStats RunStats
}

// HistoryCursor snapshots run order and compactions at open. It holds no
// database, open files or decoded run transcripts. Earlier pages exclude
// runs started in the meantime, even if their timestamps tie.
type HistoryCursor struct {
	stateDir, id string
	dirs         []string
	prefix       []RunStats // cumulative indexed totals through each directory
	compactions  compactionIndex
	next         *harness.RunRecord // one summary reserved for an earlier compaction
	before       uint64             // boundary for converted history
	prior        bool               // an imported run is still deferred
	priorContext int64              // usage after the last imported fork and reset
	priorBytes   int64              // file size at resume, even when every run was eventless
}

// Len is the number of unvisited indexed runs.
func (c *HistoryCursor) Len() int {
	if c == nil {
		return 0
	}

	return len(c.dirs)
}

// IndexStats snapshots the totals for the run directories left after
// opening, in the same order as RecentRuns. A prefix sum also records
// the peak parallelism up to that point. Each subsequent page can drop
// the visited suffix, including skipped rows, without a second query.
// A page that cannot set the context meter also probes older responses.
func (p *HistoryPage) IndexStats(ctx context.Context, stats func(i int) core.Stats) error {
	n := p.Older.Len()
	if n == 0 {
		return nil
	}
	source, hint := p.contextHint(ctx)
	prefix := make([]RunStats, n)
	total := RunStats{Prior: p.Older.prior}
	for i := range n {
		if err := ctx.Err(); err != nil {
			return err
		}
		total.Add(stats(i))
		if i == source {
			total.ContextHint = hint
		}
		prefix[i] = total
	}
	p.Older.prefix = prefix
	p.OlderStats = total

	return nil
}

// RecentRuns reads the newest count run directories, supplied in start
// order. Rewinds can cut across any page boundary, so histories with
// saved cuts use the canonical full replay before exposing any rows.
func RecentRuns(ctx context.Context, stateDir, id string, dirs []string, count int) (HistoryPage, error) {
	if err := ctx.Err(); err != nil {
		return HistoryPage{}, err
	}
	dir := filepath.Join(stateDir, "sessions")
	if count > 0 && len(dirs) > count {
		cuts, err := compaction.OpenRewinds(dir, id).Records()
		if err != nil {
			return HistoryPage{}, err
		}
		if len(cuts) == 0 {
			records, _, err := compaction.OpenLog(dir, id).Records()
			if err != nil {
				return HistoryPage{}, err
			}
			cursor := HistoryCursor{stateDir: stateDir, id: id, dirs: dirs, compactions: indexCompactions(records)}
			// A sequence bound may never appear. A stat also handles a
			// huge or incomplete last line without reading it on startup.
			if file, err := os.Stat(filepath.Join(dir, id+sessionFileSuffix)); err == nil && file.Mode().IsRegular() {
				cursor.priorBytes = file.Size()
			}

			page, err := cursor.Previous(ctx, count)
			if err == nil && page.Older != nil {
				page.Older.prior, page.Older.priorContext = page.Older.probePrior(ctx, page.Runs)
				page.OlderStats.Prior = page.Older.prior
				err = ctx.Err()
			}

			return page, err
		}
	}
	runs, err := LoadRunsContext(ctx, stateDir, id, dirs)

	return HistoryPage{Runs: runs}, err
}

// Previous reads events from at most count directories (all remaining if
// count is zero). It can be retried on error. Keep paging past a wholly
// unreadable set of summaries, as the full reader skips each such run.
func (c HistoryCursor) Previous(ctx context.Context, count int) (HistoryPage, error) {
	br := bufio.NewReaderSize(nil, replayBufferSize)
	for {
		start := 0
		if count > 0 {
			start = max(0, len(c.dirs)-count)
		}
		runs, err := readRuns(ctx, br, c.id, c.dirs[start:], c.next)
		if err != nil {
			return HistoryPage{}, err
		}
		c.dirs, c.next = c.dirs[:start], nil
		earlier := 0
		if start > 0 && len(runs) > 0 {
			earlier, err = c.reserveEarlier(ctx, earliestStart(runs))
			if err != nil {
				return HistoryPage{}, err
			}
			start = len(c.dirs)
		}
		if start == 0 {
			runs = withPriorBefore(ctx, br, c.stateDir, c.id, runs, c.before, c.priorBytes)
			if err := ctx.Err(); err != nil {
				return HistoryPage{}, err
			}
		}
		if len(runs) == 0 {
			if start == 0 {
				return HistoryPage{}, nil
			}

			continue
		}
		if err := c.compactions.placePage(ctx, runs, earlier); err != nil {
			return HistoryPage{}, err
		}
		page := HistoryPage{Runs: runs}
		if start > 0 {
			c.before = priorBoundary(ctx, runs, c.before)
			if err := ctx.Err(); err != nil {
				return HistoryPage{}, err
			}
			if c.prefix != nil {
				c.prefix = c.prefix[:start]
				page.OlderStats = c.prefix[start-1]
			}
			page.OlderStats.Prior = c.prior
			page.Older = &c
		}

		return page, nil
	}
}

// A summary rewritten after indexing can lose its start. Match place
// even when the start times on a nonempty page are no longer sorted.
func earliestStart(runs []LoadedRun) time.Time {
	first := runs[0].Record.Result.StartedAt
	for i := 1; i < len(runs); i++ {
		if at := runs[i].Record.Result.StartedAt; at.Before(first) {
			first = at
		}
	}

	return first
}

// Keep only the fields needed for display. The log can also contain
// long lists of elided tool calls. The time index holds log positions,
// so we can replay even an out-of-order page in the original log order.
type compactionIndex struct {
	events []engine.Compacted
	byTime []int // only records still unassigned to a page
}

func indexCompactions(records []compaction.Record) compactionIndex {
	idx := compactionIndex{events: make([]engine.Compacted, len(records)), byTime: make([]int, len(records))}
	for i := range records {
		idx.events[i], idx.byTime[i] = savedCompaction(&records[i]), i
	}
	slices.SortFunc(idx.byTime, func(i, j int) int {
		return idx.events[i].At.Compare(idx.events[j].At)
	})

	return idx
}

// An earlier compaction needs a run to carry it. Before promising a
// previous page, skip unusable summaries and retain the first readable
// one for that page. Its events stay deferred. If none remain, this is
// the oldest page, so imported history and place handle it as in Load.
func (c *HistoryCursor) reserveEarlier(ctx context.Context, first time.Time) (int, error) {
	// All records tied at the earliest start belong to this newer page.
	n, _ := slices.BinarySearchFunc(c.compactions.byTime, first, func(i int, at time.Time) int {
		return c.compactions.events[i].At.Compare(at)
	})
	if n == 0 {
		return 0, nil
	}
	for len(c.dirs) > 0 {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		last := len(c.dirs) - 1
		if record, ok := loadRecord(c.dirs[last]); ok && record.Result.Request.SessionID == c.id {
			c.next = &record

			return n, nil
		}
		c.dirs = c.dirs[:last]
	}

	return 0, nil
}

// Previous operates on a copy of the cursor. Reslicing this copy is
// safe, but sorting a shared suffix would break retries and other reads.
func (idx *compactionIndex) placePage(ctx context.Context, runs []LoadedRun, earlier int) error {
	page := idx.byTime[earlier:]
	if !slices.IsSorted(page) {
		page = slices.Clone(page)
		slices.Sort(page)
	}
	for _, i := range page {
		if err := ctx.Err(); err != nil {
			return err
		}
		place(runs, idx.events[i])
	}
	if earlier == 0 {
		*idx = compactionIndex{}
	} else {
		idx.byTime = idx.byTime[:earlier:earlier]
	}

	return nil
}
