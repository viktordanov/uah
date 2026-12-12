package session

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uagent/harness"
	"github.com/viktordanov/uagent/stream"

	"github.com/viktordanov/uah/internal/engine"
)

// ResponseContext is the context a successful response used, or zero
// when this response cannot update the meter.
func ResponseContext(e core.ModelResponded) int64 {
	if e.Failure != "" {
		return 0
	}

	return max(0, e.Usage.InputTokens+e.Usage.OutputTokens)
}

func hasContext(runs []LoadedRun) bool {
	for _, r := range runs {
		for _, event := range r.Events {
			switch e := event.(type) {
			case core.ModelResponded:
				if ResponseContext(e) > 0 {
					return true
				}
			case engine.Compacted:
				if e.Err == "" && !e.Interrupted {
					return true
				}
			}
		}
	}

	return false
}

// Only a page with no response or reset needs a look behind it. Find
// the last usable response, stopping at a saved compaction. A run can
// fail after successful turns and even failed responses can be billed.
func (p *HistoryPage) contextHint(ctx context.Context) (index int, used int64) {
	if hasContext(p.Runs) {
		return 0, 0
	}
	c := p.Older
	var reset time.Time
	for _, rec := range c.records {
		if rec.At.After(reset) {
			reset = rec.At
		}
	}
	buf := make([]byte, 64<<10)
	for i := range slices.Backward(c.dirs) {
		if ctx.Err() != nil {
			break
		}
		if n, stop := c.contextAt(ctx, buf, i, reset); stop {
			return i, n
		}
	}

	return 0, 0
}

// Skip unreadable summaries as readRuns does. A reserved row may still
// replay from the cursor even when its file no longer identifies it.
// Leave the meter unknown if that row or an event stream is uncertain.
func (c *HistoryCursor) contextAt(ctx context.Context, buf []byte, i int, reset time.Time) (used int64, stop bool) {
	dir := c.dirs[i]
	reserved := c.next != nil && c.next.Dir == dir
	path := filepath.Join(dir, harness.SummaryFile)
	info, err := os.Stat(path)
	if err != nil {
		return 0, reserved
	}
	if !info.Mode().IsRegular() || info.Size() > diskRecordLimit {
		return 0, true
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, reserved
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, diskRecordLimit+1))
	if len(data) > diskRecordLimit {
		return 0, true
	}
	var s stream.SummaryDTO
	if err != nil || json.Unmarshal(data, &s) != nil || s.SessionID != c.id {
		return 0, reserved
	}
	if reserved && s.RunID != c.next.Result.Request.RunID {
		return 0, true
	}
	if i > 0 && s.StartedAt.After(reset) {
		reset = time.Time{} // place assigns this reset to an earlier run
	}
	if !mayHaveUsage(s, data) {
		return 0, !reset.IsZero()
	}
	n, ok := runContext(ctx, buf, dir, reset)

	return n, !ok || n > 0 || !reset.IsZero()
}

// A running or legacy summary may have no counters at all. Only explicit
// zeroes or a failure for every response prove no usage can be restored.
func mayHaveUsage(s stream.SummaryDTO, data []byte) bool {
	if s.Status == "" || s.Status == string(core.StatusRunning) || s.V != stream.SchemaVersion {
		return true
	}
	if n := s.Stats.ModelResponses; n > 0 && n == len(s.Stats.Failures) {
		return false
	}
	if s.Stats.Tokens.Input != 0 || s.Stats.Tokens.Output != 0 {
		return true
	}
	var fields struct {
		Stats struct {
			Tokens struct{ Input, Output *int64 }
		}
	}

	return json.Unmarshal(data, &fields) != nil || fields.Stats.Tokens.Input == nil || fields.Stats.Tokens.Output == nil
}

// Decode one bounded record at a time. Usage is independent of the
// decoder's turn and tool maps, so keep neither across records. A missing
// file or oversized line leaves the actual page read retryable.
func runContext(ctx context.Context, buf []byte, dir string, after time.Time) (int64, bool) {
	path := filepath.Join(dir, harness.EventsFile)
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	snapshot := &io.LimitedReader{R: f, N: info.Size()}
	sc := bufio.NewScanner(snapshot)
	sc.Buffer(buf, diskRecordLimit+1)
	var used int64
	for ctx.Err() == nil && sc.Scan() {
		// Past the reset, skip unrelated tool and input records. An
		// escaped ASCII byte in the kind still needs the ordinary decoder.
		line := sc.Bytes()
		if after.IsZero() && !bytes.Contains(line, []byte(`"model_response"`)) && !bytes.Contains(line, []byte(`\u00`)) {
			continue
		}
		for _, event := range harness.NewDecoder().Decode(line) {
			if !after.IsZero() {
				if !event.OccurredAt().After(after) {
					continue
				}
				after = time.Time{} // place inserts the reset before the first later event
			}
			if response, ok := event.(core.ModelResponded); ok {
				if n := ResponseContext(response); n > 0 {
					used = n
				}
			}
		}
	}
	if sc.Err() != nil || snapshot.N != 0 || ctx.Err() != nil {
		return 0, false
	}

	return used, true
}
