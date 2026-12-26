package embedded_test

import (
	"bytes"
	"encoding/json/v2"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"

	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Locate a tool status before its next operation marker. Simulate
// process loss at that exact journal boundary.
func statusBoundary(t *testing.T, log []byte, want operation.Status) int {
	t.Helper()
	n := 0
	for line := range bytes.SplitSeq(log, []byte{'\n'}) {
		if len(line) == 0 {
			break
		}
		var record struct {
			Data struct {
				Item       struct{ Kind sessionstore.ItemKind }
				Operations []operation.Operation
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(line, &record))
		n += len(line) + 1
		if record.Data.Item.Kind == sessionstore.ItemToolCallStatus && len(record.Data.Operations) > 0 && record.Data.Operations[0].Status == want {
			return n
		}
	}
	t.Fatalf("missing %s tool status", want)
	return 0
}

func TestCheckpointCrashAfterPersistingACommandResult(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "old answer"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Commands: []string{"echo once >> crash-counter; echo recovered-output"}}, fakellm.Reply{Text: "done"})
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	path := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	n := statusBoundary(t, raw, operation.StatusCompleted)
	require.True(t, bytes.HasPrefix(raw[n:], []byte(`{"type":"operation"`)))
	var first fakellm.Request
	for _, extra := range []int{0, 14} {
		require.NoError(t, os.WriteFile(path, raw[:n+extra], 0o600))
		resumed, ev := e.open(t, e.compacting(0), id)
		ask(t, resumed, ev, "resume")
		require.NoError(t, resumed.Close())
		launches := hits()
		require.Equal(t, extra == 0, launches[len(launches)-1])
		requests := e.llm.Requests()
		req := requests[len(requests)-1]
		require.Len(t, req.ToolOutputs, 1)
		require.Contains(t, req.ToolOutputs[0], "recovered-output")
		if extra == 0 {
			first = req
		} else {
			require.Equal(t, first, req)
		}
		counter, err := os.ReadFile(filepath.Join(e.Workspace, "crash-counter"))
		require.NoError(t, err)
		require.Equal(t, "once\n", string(counter))
	}
}

func TestCheckpointRetainsGoalAndPastedImageReferences(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	e := newEnv(t, fakellm.Reply{Text: "understood", Gate: gate}, fakellm.Reply{Text: "square"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"}, fakellm.Reply{Text: "resumed"})
	dir := filepath.Join(e.StateDir, "sessions")
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	open := func(id string) (*session.Session, *events) {
		s, err := session.Open(t.Context(), e.compacting(0), session.Options{ID: id, Resumed: id != "", Settings: e.settings(), SessionsDir: dir})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		return s, &events{t: t, s: s}
	}
	s, ev := open("")
	objective := "keep the displayed square"
	_, err := s.SetGoal(objective)
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	_, err = s.PauseGoal()
	require.NoError(t, err)
	close(gate)
	ev.finished()
	ev.idle()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 9, 9))))
	store := images.Store{Dir: images.DirIn(e.StateDir)}
	img, err := store.Put(buf.Bytes())
	require.NoError(t, err)
	img.Label = images.Label(1)
	url, err := store.DataURL(img.Ref)
	require.NoError(t, err)
	ask(t, s, ev, images.Join("See [Image #1]", []images.Image{img}))
	require.NoError(t, s.Compact())
	ask(t, s, ev, "after")
	id := s.ID()
	require.NoError(t, s.Close())
	data, err := os.ReadFile(filepath.Join(dir, id+".checkpoint.json"))
	require.NoError(t, err)
	require.Contains(t, string(data), img.Ref)
	require.NotContains(t, string(data), url)
	resumed, ev := open(id)
	g, ok := resumed.Goal()
	require.True(t, ok)
	require.Equal(t, goal.StatusPaused, g.Status)
	require.Equal(t, objective, g.Objective)
	ask(t, resumed, ev, "resume")
	launches := hits()
	require.True(t, launches[len(launches)-1])
	requests := e.llm.Requests()
	last := requests[len(requests)-1]
	require.Equal(t, []string{url}, last.ToolImages)
	require.Contains(t, strings.Join(last.UserTexts, "\n"), objective)
}
