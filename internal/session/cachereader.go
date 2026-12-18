package session

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/usage/cachestats"
)

// CacheReader reads a session's prompt cache accounting (CacheRequests) as
// LoadRuns and CacheRequests do, but keeps what it read of each run: the
// few events the accounting reads and the run's attempt lines. Asked
// again, as /status and /usage ask after each run, it reads only the runs
// whose files changed, the new ones and the one that runs. It keeps one
// session's runs, the last asked for. Its zero value is ready, and it is
// safe for concurrent use.
type CacheReader struct {
	mu   sync.Mutex
	id   string
	runs map[string]*cachedRun // by run directory
}

// cachedRun is what CacheRequests reads of one run, and the files' sizes
// and times it was read from.
type cachedRun struct {
	events, stderr runStamp
	kept           []core.Event
	attempts       attempts
}

type runStamp struct {
	size, mod int64 // mod in nanoseconds
	ok        bool
}

func runFileStamp(path string) runStamp {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return runStamp{}
	}

	return runStamp{size: info.Size(), mod: info.ModTime().UnixNano(), ok: true}
}

// Requests is CacheRequests of the session id's runs in dirs, in start
// order, as LoadRunsContext loads them.
func (c *CacheReader) Requests(ctx context.Context, stateDir, id string, dirs []string) ([]cachestats.Request, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.id != id || c.runs == nil {
		c.id, c.runs = id, map[string]*cachedRun{}
	}
	br := bufio.NewReaderSize(nil, replayBufferSize)
	var runs []LoadedRun
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r, ok := loadRecord(dir)
		if !ok || r.Result.Request.SessionID != id {
			continue
		}
		run, err := c.read(ctx, br, dir)
		if err != nil {
			return nil, fmt.Errorf("failed to load run %s: %w", r.Result.Request.RunID, err)
		}
		seen[dir] = true
		// Clipped, so placing a compaction or a rewind copies the events
		// rather than changing the kept ones.
		runs = append(runs, LoadedRun{Record: r, Events: slices.Clip(run.kept)})
	}
	for dir := range c.runs {
		if !seen[dir] {
			delete(c.runs, dir) // a run cut from the session, or gone
		}
	}
	runs = withPrior(ctx, br, stateDir, id, runs)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runs, err := withCompactions(stateDir, id, runs)
	if err != nil {
		return nil, err
	}
	runs, err = withRewinds(stateDir, id, runs)
	if err != nil {
		return nil, err
	}

	return cacheRequests(runs, func(dir string) attempts {
		if run, ok := c.runs[dir]; ok {
			return run.attempts
		}

		return readAttempts(filepath.Join(dir, harness.StderrFile))
	}), nil
}

// read is what the accounting reads of the run in dir, read again when
// its events or its stderr.log changed since the last time.
func (c *CacheReader) read(ctx context.Context, br *bufio.Reader, dir string) (*cachedRun, error) {
	events := runFileStamp(filepath.Join(dir, harness.EventsFile))
	stderr := runFileStamp(filepath.Join(dir, harness.StderrFile))
	run := c.runs[dir]
	if run == nil || !events.ok || run.events != events {
		all, err := loadEvents(ctx, br, dir)
		if err != nil {
			delete(c.runs, dir)

			return nil, err
		}
		run = &cachedRun{events: events, kept: keepForCache(all), stderr: stderr, attempts: readAttempts(filepath.Join(dir, harness.StderrFile))}
		if events.ok {
			c.runs[dir] = run
		}

		return run, nil
	}
	if run.stderr != stderr {
		run.stderr, run.attempts = stderr, readAttempts(filepath.Join(dir, harness.StderrFile))
	}

	return run, nil
}

// keepForCache keeps the events CacheRequests reads. Each stretch of the
// others becomes one placeholder at the stretch's latest time, so a
// compaction or a rewind placed among the kept events (place) lands
// between the same two kept events as among all of them.
func keepForCache(events []core.Event) []core.Event {
	var kept []core.Event
	var gap *timeOnly
	for _, e := range events {
		switch e.(type) {
		case core.ControlInput, core.UserMessage, core.TurnStarted, core.ModelResponded, engine.Compacted, engine.Rewound:
			kept, gap = append(kept, e), nil
		default:
			if at := e.OccurredAt(); gap == nil {
				gap = &timeOnly{at: at}
				kept = append(kept, gap)
			} else if at.After(gap.at) {
				gap.at = at
			}
		}
	}

	return kept
}

// timeOnly stands for events the accounting does not read: only their
// latest time is kept.
type timeOnly struct{ at time.Time }

func (t *timeOnly) OccurredAt() time.Time { return t.at }
