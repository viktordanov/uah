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

	"github.com/viktordanov/uah-core/run/core"
	"github.com/viktordanov/uah-core/run/harness"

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
func withPrior(ctx context.Context, br *bufio.Reader, stateDir, id string, runs []LoadedRun) []LoadedRun {
	return withPriorBefore(ctx, br, stateDir, id, runs, 0, -1)
}

// priorBoundary carries the first item's sequence across page boundaries.
// A whole page can consist of runs which failed before writing an item.
func priorBoundary(ctx context.Context, runs []LoadedRun, later uint64) uint64 {
	for _, r := range runs {
		if ctx.Err() != nil {
			return later
		}
		if first, ok := firstSequence(ctx, r.Record.Dir, 0); ok && first != 0 {
			return first
		}
	}

	return later
}

// Only converted sessions need a prefix scan. A native session normally
// starts at sequence one, so checking the earliest saved run suffices.
// Empty runs can precede the first sequence, even across several pages.
func (c *HistoryCursor) deferredBoundary(ctx context.Context) (uint64, bool) {
	for _, dir := range c.dirs {
		if ctx.Err() != nil {
			return 0, false
		}
		_, data, ok := c.probeSummary(dir)
		if !ok {
			return 0, false
		}
		if data == nil {
			continue
		}
		first, ok := firstSequence(ctx, dir, diskRecordLimit)
		if !ok || first != 0 {
			return first, ok
		}
	}

	return c.before, true
}

// probePrior counts a converted prefix without retaining it. Only a
// page with no usable meter needs to decode its response records.
func (c *HistoryCursor) probePrior(ctx context.Context, recent []LoadedRun) (bool, int64) {
	if c.priorBytes == 0 || strings.HasPrefix(c.id, SubagentIDPrefix) {
		return false, 0
	}
	dir := filepath.Join(c.stateDir, "sessions")
	data, bounded := probeMetadata(sidecarPath(dir, c.id))
	var sc Sidecar
	if !bounded || data != nil && json.Unmarshal(data, &sc) == nil && sc.Parent != "" {
		return false, 0
	}
	before, ok := c.deferredBoundary(ctx)
	if !ok || before == 1 {
		return false, 0
	}
	f, err := os.Open(filepath.Join(dir, c.id+sessionFileSuffix))
	if err != nil {
		return false, 0
	}
	defer f.Close()
	var found, invalid bool
	meter := !hasContext(recent)
	reset := c.lastReset()
	probe := contextProbe{after: reset}
	err = sessionfile.VisitPrefix(replayReader{ctx, io.LimitReader(f, c.priorBytes)}, priorLimit(before), func(it sessionfile.Item) error {
		if it.Kind == sessionfile.KindFork {
			found, invalid = false, false
			probe = contextProbe{after: reset}
		} else if !invalid {
			data, err := eventData(it)
			found, invalid = true, err != nil
			if !invalid && meter && (it.Kind == sessionfile.KindModelResponse || probe.after != nil) {
				line, err := priorLine(it, data)
				invalid = err != nil
				probe.observe(line)
			}
		}

		return ctx.Err()
	})
	if err != nil || invalid || !found {
		return false, 0
	}

	return true, probe.used
}

func priorLimit(before uint64) int {
	if before > 0 {
		return int(before - 1)
	}

	return 0
}

// A negative size reads the current file during eager replay. A paged
// replay must not include bytes written since the cursor was opened.
func withPriorBefore(ctx context.Context, br *bufio.Reader, stateDir, id string, runs []LoadedRun, later uint64, size int64) []LoadedRun {
	if size == 0 || ctx.Err() != nil || subagent(stateDir, id) {
		return runs
	}
	before := priorBoundary(ctx, runs, later)
	if before == 1 || ctx.Err() != nil {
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
	h, page, err := sessionfile.ReadFrom(replayReader{ctx, src}, sessionfile.BeforeFirst, priorLimit(before))
	if err != nil {
		return runs // no file, or one this version does not read: the runs are the transcript, as before
	}
	items := page.Items
	for i, it := range slices.Backward(items) {
		if ctx.Err() != nil {
			return runs
		}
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
		if ctx.Err() != nil {
			return runs
		}
		data, err := eventData(it)
		if err != nil {
			return runs
		}
		line, err := priorLine(it, data)
		if err != nil {
			return runs
		}
		buf.Write(append(line, '\n'))
	}
	br.Reset(replayReader{ctx, &buf})
	events, err := decodeEvents(ctx, br)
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

// priorLine supplies the same event shape to the meter and full replay.
func priorLine(it sessionfile.Item, data json.RawMessage) ([]byte, error) {
	return json.Marshal(struct {
		Sequence   uint64
		RecordedAt time.Time
		Kind       sessionfile.Kind
		Data       json.RawMessage
	}{it.Sequence, it.RecordedAt, it.Kind, data})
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

// firstSequence returns zero for an empty run and false for an
// inconclusive boundary. Only deferred runs use a bounded probe. The
// actual page keeps the full reader's handling of an unterminated item.
func firstSequence(ctx context.Context, runDir string, limit int64) (uint64, bool) {
	path := filepath.Join(runDir, harness.EventsFile)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var src io.Reader = f
	if limit > 0 {
		src = io.LimitReader(f, limit+1)
	}
	line, err := bufio.NewReader(replayReader{ctx, src}).ReadBytes('\n')
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return 0, true
	}
	if ctx.Err() != nil || limit > 0 && (err != nil || int64(len(line)) > limit) {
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
