package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// Summaries can lose their start order after indexing. A clock adjustment
// can also put the log itself out of time order. Reuse the same cursor for
// several page sizes so sorting an aliased slice would spoil a later read.
func TestRecentRunsIndexedCompactions(t *testing.T) {
	root := t.TempDir()
	const id = "mixed"
	sessionFile(t, root, id)
	var dirs []string
	for i, start := range []int64{10, 31, 20, 20, 40, 60, 55, 80, 80} {
		dir := t.TempDir()
		dirs = append(dirs, dir)
		data, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: time.Unix(start, 0).UTC()})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), data, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
	}
	log := compaction.OpenLog(filepath.Join(root, "sessions"), id)
	times := []int64{80, 9, 65, 21, 20, 40, 80, 56, 20, 60, 55, 31, 85, 10, 55, 19, 39, 61}
	for i, at := range times {
		require.NoError(t, log.Append(compaction.Record{At: time.Unix(at, 0).UTC(), Covered: i + 1, Hash: "snapshot", Trigger: compaction.TriggerClear, Summary: fmt.Sprint(i)}))
	}
	full, err := LoadRuns(root, id, dirs)
	require.NoError(t, err)
	for _, size := range []int{1, 2, 3} {
		last, err := RecentRuns(t.Context(), root, id, dirs, size)
		require.NoError(t, err)
		require.NotNil(t, last.Older)
		for _, step := range []int{0, 1, 2, 4} {
			var got []LoadedRun
			left := len(times)
			for page := last; ; {
				for _, run := range page.Runs {
					for _, e := range run.Events {
						if _, ok := e.(engine.Compacted); ok {
							left--
						}
					}
				}
				got = append(page.Runs, got...)
				cursor := page.Older
				if cursor == nil {
					break
				}
				require.Len(t, cursor.compactions.byTime, left)
				before := slices.Clone(cursor.compactions.byTime)
				page, err = cursor.Previous(t.Context(), step)
				require.NoError(t, err)
				require.Equal(t, before, cursor.compactions.byTime, "a read must preserve the previous cursor")
			}
			require.Zero(t, left)
			require.Equal(t, full, got, "first %d then %d", size, step)
		}
	}
}

// A partial placement must not consume the cursor's index. The earlier
// prefix excludes the two resets tied on the page boundary.
func TestPageCompactionsCancelAndRetry(t *testing.T) {
	var records []compaction.Record
	for i, at := range []int64{5, 1, 3, 5, 3, 4} {
		records = append(records, compaction.Record{At: time.Unix(at, 0), Summary: fmt.Sprint(i)})
	}
	idx := indexCompactions(records)
	before := slices.Clone(idx.byTime)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	trigger := &cancelReplay{ctx, cancel, 2}
	require.ErrorIs(t, idx.placePage(trigger, make([]LoadedRun, 1), 1), context.Canceled)
	require.Equal(t, before, idx.byTime)
	runs := make([]LoadedRun, 1)
	require.NoError(t, idx.placePage(t.Context(), runs, 1))
	require.Equal(t, []int{1}, idx.byTime)
	var summaries []string
	for _, event := range runs[0].Events {
		summaries = append(summaries, event.(engine.Compacted).Summary)
	}
	require.Equal(t, []string{"2", "4", "5", "0", "3"}, summaries)
}
