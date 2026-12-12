package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uagent/harness"
	"github.com/viktordanov/uagent/stream"
)

// The earliest page can hold only an empty failed run. The first actual
// sequence lives on the next page, which was read first.
func TestRecentRunsPreservesImportedHistoryAndForkBoundaries(t *testing.T) {
	for _, tc := range []struct {
		id    string
		kinds []string
		want  []string
	}{
		{"import", []string{"msg", "msg", "msg", "msg"}, []string{"message 1", "message 2", "message 3"}},
		{"fork", []string{"msg", "fork", "msg", "msg"}, []string{"message 3"}},
		{SubagentIDPrefix + "child", []string{"msg", "msg", "msg", "msg"}, nil},
	} {
		t.Run(tc.id, func(t *testing.T) {
			state := t.TempDir()
			sessionFile(t, state, tc.id, tc.kinds...)
			var dirs []string
			for i := range 2 {
				dir := runFrom(t, 4).Record.Dir
				dirs = append(dirs, dir)
				summary, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprintf("run-%d", i), SessionID: tc.id, StartedAt: time.Unix(int64(i)+1, 0)})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, harness.SummaryFile), summary, 0o600))
				if i == 0 {
					require.NoError(t, os.WriteFile(filepath.Join(dir, harness.EventsFile), nil, 0o600))
				}
			}
			all, err := LoadRuns(state, tc.id, dirs)
			require.NoError(t, err)
			page, err := RecentRuns(t.Context(), state, tc.id, dirs, 1)
			require.NoError(t, err)
			require.Len(t, page.Runs, 1)
			require.NotNil(t, page.Older)
			first, err := page.Older.Previous(t.Context(), 1)
			require.NoError(t, err)
			require.Nil(t, first.Older)
			require.Equal(t, all, append(first.Runs, page.Runs...))
			if tc.want == nil {
				assert.False(t, first.Runs[0].IsPrior())
			} else {
				require.True(t, first.Runs[0].IsPrior())
				assert.Equal(t, tc.want, messages(first.Runs[0]))
			}
		})
	}
}
