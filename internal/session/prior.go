package session

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uagent/harness"

	"github.com/viktordanov/uah/internal/sessionfile"
)

// withPrior puts in front of the runs, as a run of its own with no run ID
// and no directory (IsPrior), the session file's items from before the
// first run: history another program wrote, such as a conversation
// converted from another harness, which no run record holds. A session
// whose first run with an item starts at the first item has none, and its
// file is not read. A subagent has none: a forked one's session starts
// with a copy of its parent's history, which is the parent's, and only
// uah writes subagents. Neither has a copy up to a fork item, the
// runner's own fork. The history is an addition: a session file that does
// not read leaves the runs as they are.
func withPrior(br *bufio.Reader, stateDir, id string, runs []LoadedRun) []LoadedRun {
	return withPriorBefore(br, stateDir, id, runs, 0, -1)
}

// priorBoundary carries the first item's sequence across page boundaries.
// A whole page can consist of runs which failed before writing an item.
func priorBoundary(runs []LoadedRun, later uint64) uint64 {
	for _, r := range runs {
		if first, ok := firstSequence(r.Record.Dir); ok {
			return first
		}
	}

	return later
}

// Only converted sessions need a prefix scan. A native session normally
// starts at sequence one, so checking the earliest saved run suffices.
// Empty runs can precede the first sequence, even across several pages.
func (c *HistoryCursor) hasPrior(ctx context.Context) bool {
	if c.priorBytes == 0 || subagent(c.stateDir, c.id) {
		return false
	}
	before := c.before
	for _, dir := range c.dirs {
		if ctx.Err() != nil {
			return false
		}
		first, ok := firstSequence(dir)
		if !ok {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, harness.SummaryFile)); err != nil || !info.Mode().IsRegular() {
			continue
		}
		if record, ok := loadRecord(dir); ok && record.Result.Request.SessionID == c.id {
			before = first

			break
		}
	}
	if before == 1 {
		return false
	}
	f, err := os.Open(filepath.Join(c.stateDir, "sessions", c.id+sessionFileSuffix))
	if err != nil {
		return false
	}
	defer f.Close()
	// Match withPriorBefore's final fork and commit boundaries without
	// materializing the transcript or running the event decoder at open.
	var found, invalid bool
	err = sessionfile.VisitPrefix(io.LimitReader(f, c.priorBytes), priorLimit(before), func(it sessionfile.Item) error {
		if it.Kind == sessionfile.KindFork {
			found, invalid = false, false
		} else if !invalid {
			_, err := eventData(it)
			found, invalid = true, err != nil
		}

		return ctx.Err()
	})

	return err == nil && found && !invalid
}

func priorLimit(before uint64) int {
	if before > 0 {
		return int(before - 1)
	}

	return 0
}

// A negative size reads the current file during eager replay. A paged
// replay must not include bytes written since the cursor was opened.
func withPriorBefore(br *bufio.Reader, stateDir, id string, runs []LoadedRun, later uint64, size int64) []LoadedRun {
	if size == 0 || subagent(stateDir, id) {
		return runs
	}
	before := priorBoundary(runs, later)
	if before == 1 {
		return runs
	}
	f, err := os.Open(filepath.Join(stateDir, "sessions", id+sessionFileSuffix))
	if err != nil {
		return runs
	}
	defer f.Close()
	var src io.Reader = f
	if size >= 0 {
		src = io.LimitReader(f, size)
	}
	h, page, err := sessionfile.ReadFrom(src, sessionfile.BeforeFirst, priorLimit(before))
	if err != nil {
		return runs // no file, or one this version does not read: the runs are the transcript, as before
	}
	items := page.Items
	for i, it := range slices.Backward(items) {
		if it.Kind == sessionfile.KindFork {
			items = items[i+1:] // what came before is the parent's

			break
		}
	}
	if len(items) == 0 {
		return runs
	}
	var buf bytes.Buffer
	for _, it := range items {
		data, err := eventData(it)
		if err != nil {
			return runs
		}
		line, err := json.Marshal(struct {
			Sequence   uint64
			RecordedAt time.Time
			Kind       sessionfile.Kind
			Data       json.RawMessage
		}{it.Sequence, it.RecordedAt, it.Kind, data})
		if err != nil {
			return runs
		}
		buf.Write(append(line, '\n'))
	}
	br.Reset(&buf)
	events, err := decodeEvents(br)
	if err != nil {
		return runs
	}
	start, end := items[0].RecordedAt, items[len(items)-1].RecordedAt
	prior := LoadedRun{
		Record: harness.RunRecord{Complete: true, Result: core.Result{
			Request: core.Request{SessionID: cmp.Or(h.ID, id)}, Status: core.StatusOK,
			StartedAt: start, Wall: end.Sub(start),
		}},
		Events: events,
	}

	return append([]LoadedRun{prior}, runs...)
}

// eventData is an item's data as a run's events file has it: a
// tool_call_status item's operation snapshots, which the session file keeps
// beside the item, go inside it, where the decoders find a call's result.
func eventData(it sessionfile.Item) (json.RawMessage, error) {
	if len(it.Operations) == 0 {
		return it.Data, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(it.Data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("operation snapshots need an item object")
	}
	ops, err := json.Marshal(it.Operations)
	if err != nil {
		return nil, err
	}
	fields["Operations"] = ops

	return json.Marshal(fields)
}

// IsPrior reports whether a loaded run is the history before a session's
// first run (withPrior), which has no run record.
func (r LoadedRun) IsPrior() bool { return r.Record.Dir == "" && r.Record.Result.Request.RunID == "" }

// firstSequence is the Sequence of a run's first item; ok is false when
// the run has none (it failed before its first) or its events do not read.
func firstSequence(runDir string) (uint64, bool) {
	path := filepath.Join(runDir, harness.EventsFile)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return 0, false
	}
	var it struct{ Sequence uint64 }
	if json.Unmarshal(line, &it) != nil || it.Sequence == 0 {
		return 0, false
	}

	return it.Sequence, true
}

// subagent reports whether a session is a subagent: by its ID, or by the
// parent its sidecar names.
func subagent(stateDir, id string) bool {
	if strings.HasPrefix(id, SubagentIDPrefix) {
		return true
	}
	sc, found, err := ReadSidecar(filepath.Join(stateDir, "sessions"), id)

	return err == nil && found && sc.Parent != ""
}
