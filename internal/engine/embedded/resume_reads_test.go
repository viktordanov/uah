package embedded

import (
	"io/fs"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/coordinator"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/compaction"
)

// Prefix validation has already finished. A covered prompt alone must
// not cause another lookup. A missing active record must still fail so
// the caller can fall back to the full log before the first append.
func TestCheckpointReadsOnlyActiveRecords(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, err := localfile.New(t.TempDir())
	require.NoError(t, err)
	raw := []llm.Item{
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}},
		{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "check api/a.go"}},
	}
	rec, err := compaction.NewRecordCovering(raw, 1, "summary", compaction.TriggerManual, "test", time.Now())
	require.NoError(t, err)
	in := inbox.Input{Kind: inbox.InputExternal, ID: "task", Payload: []byte(`"check api/a.go"`)}
	items := []sessionstore.Item{{Sequence: 1, Kind: sessionstore.ItemInput, Data: in}}
	d, err := prepareResume(&coordinator.Recovery{Input: raw[1:]}, rec, items)
	require.NoError(t, err)
	p := restoredPrefix{Checkpoint: &localfile.Checkpoint{}, resumeData: d}
	p.Resume.Snapshot.Session.ID = "missing"
	p.Cursor.Sequence = 1
	p.Index.Offsets = []int64{1}

	require.NoError(t, p.readActive(ctx, store))
	require.Empty(t, p.active)
	p.Active.Start = 1
	require.ErrorIs(t, p.readActive(ctx, store), fs.ErrNotExist)
	p.Active.Start = 2
	require.ErrorContains(t, p.readActive(ctx, store), "invalid active item range")
}
