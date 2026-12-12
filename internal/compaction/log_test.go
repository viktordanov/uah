package compaction_test

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

func TestLog_SkipsUnreadableLinesAndEndsACutLine(t *testing.T) {
	log := compaction.OpenLog(t.TempDir(), "s1")
	rec, corrupt, err := log.Last()
	require.NoError(t, err)
	assert.Nil(t, rec, "no log yet")
	assert.Zero(t, corrupt)

	first := compaction.Record{Covered: 3, Hash: "h1", Summary: "one", Trigger: compaction.TriggerManual, At: time.Unix(1, 0).UTC()}
	require.NoError(t, log.Append(first))
	f, err := os.OpenFile(log.Path(), os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(t, err)
	_, err = f.WriteString("not json\n{\"covered\":0}\n{\"covered\":5,\"hash\":\"h2\",\"summ") // a crash mid-write
	require.NoError(t, err)
	require.NoError(t, f.Close())

	rec, corrupt, err = log.Last()
	require.NoError(t, err)
	assert.Equal(t, 3, corrupt)
	assert.Equal(t, &first, rec, "the last readable record applies")

	second := compaction.Record{Covered: 7, Hash: "h3", Summary: "two", Trigger: compaction.TriggerAuto, At: time.Unix(2, 0).UTC()}
	require.NoError(t, log.Append(second))
	records, corrupt, err := log.Records()
	require.NoError(t, err)
	assert.Equal(t, 3, corrupt, "the cut line was ended, so the new one reads")
	assert.Equal(t, []compaction.Record{first, second}, records)
}

func TestLog_InvalidCompactionRanges(t *testing.T) {
	t.Parallel()
	history := []llm.Item{msg(llm.RoleSystem, "system"), msg(llm.RoleUser, "before"), msg(llm.RoleAssistant, "answer")}
	original, err := compaction.NewRecord(history, "valid", compaction.TriggerManual, "model", time.Unix(1, 0).UTC())
	require.NoError(t, err)
	log := compaction.OpenLog(t.TempDir(), "ranges")
	require.NoError(t, log.Append(original))
	for _, bounds := range [][2]int{{math.MaxInt, 0}, {original.Covered, -1}, {original.Covered, original.Covered + 1}, {-1, 0}} {
		bad := original
		bad.Covered, bad.Floor = bounds[0], bounds[1]
		require.NoError(t, log.Append(bad))
		_, err := compaction.Apply(history, bad)
		require.ErrorIs(t, err, compaction.ErrMismatch)
	}
	latest, corrupt, err := log.Last()
	require.NoError(t, err)
	require.Equal(t, 4, corrupt)
	require.Equal(t, &original, latest)
	_, err = compaction.Apply(history, *latest)
	require.NoError(t, err)
	for _, n := range []int{-1, len(history), math.MaxInt} {
		_, err := compaction.NewRecordCovering(history, n, "bad", compaction.TriggerManual, "model", time.Time{})
		require.ErrorIs(t, err, compaction.ErrMismatch)
	}
}
