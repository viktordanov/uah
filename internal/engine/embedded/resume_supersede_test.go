package embedded

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
)

// A report cannot select a path, but it can still supersede an active
// response after a clear. Compare the real indexed read and full log.
func TestCheckpointNonDiscoveringSteer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, id string
		answered bool
	}{
		{"report", "uah-report-note", true}, {"opt out", "uah-no-discovery-event", true},
		{"pending report", "uah-report-late", false}, {"ordinary", "second", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			store, err := localfile.New(dir)
			require.NoError(t, err)
			const id = "replay"
			_, err = store.Create(ctx, id)
			require.NoError(t, err)
			input := func(kind inbox.InputKind, key, text string) {
				t.Helper()
				payload, err := json.Marshal(text)
				require.NoError(t, err)
				require.NoError(t, store.AppendInput(ctx, id, inbox.Input{Kind: kind, ID: inbox.ID(key), Payload: payload}))
			}
			var turn session.TurnID
			advance := func(next session.TurnID) {
				t.Helper()
				require.NoError(t, store.AppendTurn(ctx, id, session.Turn{ID: next, Type: session.TurnRegular, PreviousTurnID: turn}))
				turn = next
			}
			input(inbox.InputExternal, "first", "inspect api/task.go")
			advance("interrupted")
			marker := preparedID + clearBaseline + liveBaseline + activeBaseline + fingerprint("first") + ".guid:root:sandbox:instructions"
			input(inbox.InputDeveloper, marker, contextprep.Open+"\nnew baseline")
			input(inbox.InputExternal, tc.id, "report only")
			advance("steered")
			if tc.answered {
				require.NoError(t, store.AppendModelResponse(ctx, id, sessionstore.ModelResponse{TurnID: turn}))
				advance("next")
			}
			full, err := allItems(ctx, store, id)
			require.NoError(t, err)
			stat, err := os.Stat(filepath.Join(dir, id+".session.jsonl"))
			require.NoError(t, err)
			cursor := localfile.Cursor{TurnID: turn, Sequence: full[len(full)-1].Sequence, Offset: stat.Size()}
			require.NoError(t, store.SaveCheckpoint(ctx, id, cursor, "summary", func(items []sessionstore.Item) (jsontext.Value, error) {
				var d resumeData
				d.Recent, err = indexTasks(items)
				if err != nil {
					return nil, err
				}
				d.keepMetadata(items, nil)

				return json.Marshal(d)
			}))
			cp, err := store.ReadCheckpoint(ctx, id, "summary")
			require.NoError(t, err)
			p := restoredPrefix{Checkpoint: cp}
			require.NoError(t, json.Unmarshal(cp.Data, &p.resumeData))
			require.NoError(t, p.readActive(ctx, store))
			want, pending := pendingClear(full, nil, nil, engine.Options{})
			require.Equal(t, []string{"api/task.go"}, replayPrepared(full, nil).paths)
			replayed := replayWithClear(p.Metadata, nil, nil, nil, p.Recent)
			require.Equal(t, replayPrepared(full, nil).paths, replayed.paths, "surviving task changed")
			match, requested := pendingClear(p.Metadata, nil, nil, engine.Options{})
			require.Equal(t, want, match, "marker changed")
			require.Equal(t, pending, requested, "completion changed")
			live, boundary := restoredBoundary(full, nil, want, true)
			got, actual := restoredBoundary(p.Metadata, nil, want, true)
			require.Equal(t, live, got, "lost pending inputs")
			require.Equal(t, boundary, actual, "lost pending boundary")
		})
	}
}

// A legacy idle marker immediately follows the opening settings. A
// filtered checkpoint must retain that evidence without turning two
// nonadjacent records into an idle clear.
func TestCheckpointClearMarkerParity(t *testing.T) {
	t.Parallel()

	const request = "test-request"
	for _, tc := range []struct {
		name, marker string
		idle, gap    bool
	}{
		{"legacy idle", preparedID + clearBaseline + "old:rules", true, false},
		{"legacy live", preparedID + clearBaseline + "old:rules", false, true},
		{"idle", markClear(preparedID+"new:rules", request, true), true, false},
		{"live", markClear(preparedID+"new:rules", request, false), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var full []sessionstore.Item
			add := func(kind inbox.InputKind, id string) {
				full = append(full, sessionstore.Item{Kind: sessionstore.ItemInput, Sequence: sessionstore.Sequence(len(full) + 1), Data: inbox.Input{Kind: kind, ID: inbox.ID(id)}})
			}
			add(inbox.InputExternal, "earlier")
			if tc.gap {
				add(inbox.InputControl, discoveryOff+"opening")
				add(inbox.InputControl, "other")
			} else {
				add(inbox.InputControl, discoveryOn+"opening")
			}
			add(inbox.InputDeveloper, tc.marker)
			add(inbox.InputExternal, "later")
			var d resumeData
			d.keepMetadata(full, nil)
			opts := engine.Options{Clear: true, ClearID: clearRequestID(tc.marker)}
			id, requested := pendingClear(d.Metadata, nil, nil, opts)
			require.True(t, requested)
			require.Equal(t, tc.marker, id)
			live, boundary := restoredBoundary(full, nil, id, true)
			require.NotNil(t, live)
			require.Equal(t, tc.idle, live.idle)
			got, after := restoredBoundary(d.Metadata, nil, id, true)
			require.Equal(t, live, got)
			require.Equal(t, boundary, after)
			if tc.idle {
				require.Equal(t, 1, after.unanswered)
			} else {
				require.Equal(t, 2, after.unanswered)
			}
		})
	}
}
