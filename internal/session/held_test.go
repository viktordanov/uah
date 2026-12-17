package session_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/codereview"
	"github.com/viktordanov/uah/internal/session"
)

// heldOnDisk waits until the sidecar keeps want as the held messages.
func heldOnDisk(t *testing.T, dir, id string, want ...string) {
	t.Helper()
	assert.Eventually(t, func() bool {
		sc, _, err := session.ReadSidecar(dir, id)
		return err == nil && slices.Equal(want, sc.Held)
	}, 5*time.Second, 5*time.Millisecond, "the sidecar keeps %q held", want)
}

// TestSession_KeepsHeldMessagesAcrossRestarts pins that a message held for
// the next run (here a `!` command's record) is in the sidecar, survives a
// close, and goes first with the next message after a resume without
// starting a run of its own; once a run has taken it, the sidecar drops it
// (ledger item 166). A session that only holds messages counts as used.
func TestSession_KeepsHeldMessagesAcrossRestarts(t *testing.T) {
	stateDir := t.TempDir()
	dir := filepath.Join(stateDir, "sessions")
	eng := newFakeEngine(fakeCaps{})
	opts := session.Options{Settings: settings(), SessionsDir: dir, Source: session.SourceRun, Shell: shellRunner(t)}
	s, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	h := &harness{t: t, eng: eng, s: s}
	res, err := s.RunShell(t.Context(), "echo kept")
	require.NoError(t, err)
	h.until(isType[session.ShellFinished])
	heldOnDisk(t, dir, s.ID(), res.Text())
	require.NoError(t, s.Close())
	heldOnDisk(t, dir, s.ID(), res.Text())
	used, err := session.Used(stateDir, s.ID())
	require.NoError(t, err)
	assert.True(t, used, "the held record is history: --session-id cannot take the ID again")
	infos, err := session.WithHistory(stateDir, nil)
	require.NoError(t, err)
	require.Len(t, infos, 1, "--last finds it, though it never ran")
	assert.True(t, infos[0].Held)

	opts.ID, opts.Resumed = s.ID(), true
	resumed, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Close() })
	h = &harness{t: t, eng: eng, s: resumed}
	select {
	case <-eng.started:
		t.Fatal("a held message is not sent by itself")
	case <-time.After(50 * time.Millisecond):
	}
	_, err = resumed.Submit("why?")
	require.NoError(t, err)
	run := h.nextRun()
	require.Len(t, run.req.Messages, 2)
	assert.Equal(t, res.Text(), run.req.Messages[0].Text)
	assert.True(t, session.IsReportID(run.req.Messages[0].ID))
	assert.False(t, session.IsReportID(run.req.Messages[1].ID))
	assert.Equal(t, "why?", run.req.Messages[1].Text)
	run.sink(core.UserMessage{At: time.Now(), ID: run.req.Messages[0].ID, Text: res.Text()})
	heldOnDisk(t, dir, resumed.ID())
}

// TestSession_RestoredReviewSaysSo shows a notice when the held messages
// a session resumes with include a review's hand-over.
func TestSession_RestoredReviewSaysSo(t *testing.T) {
	dir := t.TempDir()
	eng := newFakeEngine(fakeCaps{})
	opts := session.Options{Settings: settings(), SessionsDir: dir, Source: session.SourceRun}
	s, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	writeHeld(t, dir, s.ID(), "<user_action>\n  <context>User initiated a review task.</context>\n  <action>review</action>\n</user_action>")

	opts.ID, opts.Resumed = s.ID(), true
	resumed, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resumed.Close() })
	h := &harness{t: t, eng: eng, s: resumed}
	n := h.until(func(e core.Event) bool {
		n, ok := e.(session.Notice)
		return ok && n.Level == session.LevelInfo
	}).(session.Notice)
	assert.Equal(t, "the review's findings go to the agent with the next message", n.Message)

	writeHeld(t, dir, s.ID(), codereview.ExitMessage(codereview.Output{}, true))
	interrupted, err := session.Open(context.Background(), eng, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = interrupted.Close() })
	h = &harness{t: t, eng: eng, s: interrupted}
	n = h.until(func(e core.Event) bool {
		n, ok := e.(session.Notice)
		return ok && n.Level == session.LevelInfo
	}).(session.Notice)
	assert.Equal(t, "the agent learns with the next message that the review was interrupted", n.Message)
}

// writeHeld sets the sidecar's held messages, as an earlier process left
// them.
func writeHeld(t *testing.T, dir, id string, held ...string) {
	t.Helper()
	path := filepath.Join(dir, id+".uah.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var sc map[string]any
	require.NoError(t, json.Unmarshal(data, &sc))
	sc["held"] = held
	data, err = json.Marshal(sc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

// TestWithHistory_HeldMessagesAreTheLatestActivity: a session with history
// but no run (a converted one) whose sidecar holds later messages sorts by
// their time, so --last finds it; without them, by its last item's.
func TestWithHistory_HeldMessagesAreTheLatestActivity(t *testing.T) {
	stateDir := t.TempDir()
	dir := filepath.Join(stateDir, "sessions")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	data, err := os.ReadFile(filepath.Join("..", "sessionfile", "testdata", "recorded.session.jsonl"))
	require.NoError(t, err)
	later := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	for _, id := range []string{"held", "plain"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".session.jsonl"), data, 0o600))
		sc := map[string]any{"source": "tui", "created": "2026-01-01T00:00:00Z", "last_activity": later}
		if id == "held" {
			sc["held"] = []string{"a review"}
		}
		raw, err := json.Marshal(sc)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, id+".uah.json"), raw, 0o600))
	}

	infos, err := session.WithHistory(stateDir, nil)

	require.NoError(t, err)
	require.Len(t, infos, 2)
	assert.Equal(t, "held", infos[0].ID, "the latest")
	assert.True(t, later.Equal(infos[0].LastActivity))
	assert.True(t, infos[1].LastActivity.Before(later), "the last item's time")
}

// Only an aligned, unique, verified ID may turn held text into a tool
// notification. Older sidecars without IDs keep plain messages.
func TestSession_HeldNotificationIDs(t *testing.T) {
	const id = session.InjectedIDPrefix + "00000000-0000-4000-8000-000000000001"
	const other = session.InjectedIDPrefix + "00000000-0000-4000-8000-000000000002"
	for _, tc := range []struct {
		name     string
		ids      []string
		accepted string
	}{
		{"unique", []string{id, other}, id},
		{"duplicate", []string{id, id}, ""},
		{"too few", []string{id}, ""},
		{"too many", []string{id, other, ""}, ""},
		{"wrong prefix", []string{"foreign-00000000-0000-4000-8000-000000000001", ""}, ""},
		{"bad uuid", []string{session.InjectedIDPrefix + "missing", ""}, ""},
		{"legacy", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			eng := newFakeEngine(fakeCaps{})
			opts := session.Options{ID: session.NewSubagentID(), Resumed: true, Settings: settings(), SessionsDir: dir}
			sc := session.Sidecar{Source: session.SourceSubagent, Created: time.Now(), Held: []string{"same", "same"}, HeldIDs: tc.ids}
			data, err := json.Marshal(sc)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(dir, opts.ID+".uah.json"), data, 0o600))
			s, err := session.Open(t.Context(), eng, opts)
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			h := &harness{t: t, eng: eng, s: s}
			_, err = s.Submit("continue")
			require.NoError(t, err)
			run := h.nextRun()
			msgs := run.req.Messages
			require.Len(t, msgs, 3)
			require.NotEqual(t, msgs[0].ID, msgs[1].ID)
			if tc.accepted != "" {
				require.Equal(t, tc.ids[0], msgs[0].ID)
				require.Equal(t, tc.ids[1], msgs[1].ID)
			} else {
				for _, m := range msgs {
					require.False(t, strings.HasPrefix(m.ID, session.InjectedIDPrefix))
				}
			}
			run.finish(core.StatusOK)
			h.until(isType[session.Idle])
		})
	}
}

func TestSubmissionBytes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id      string
		n       int
		limited bool
		want    string
	}{
		{"ordinary", 0, false, "世\n\nhook"},
		{"uah-submitted-3-id", 3, true, "世"},
		{session.NoDiscoveryPrefix + "uah-submitted-3-id", 3, true, "世"},
		{"uah-submitted-2-id", 2, true, ""},
		{"uah-submitted-4-id", 4, true, ""},
		{"uah-submitted-9-id", 9, true, "世\n\nhook"},
		{"uah-submitted-20-id", 20, true, ""},
		{"uah-submitted-9", 0, true, ""},
		{"uah-submitted-NaN-id", 0, true, ""},
		{"uah-report-id", 0, true, ""},
	} {
		n, limited := session.SubmissionBytes(tc.id)
		assert.Equal(t, tc.n, n, tc.id)
		assert.Equal(t, tc.limited, limited, tc.id)
		assert.Equal(t, tc.want, session.UserText(tc.id, "世\n\nhook"), tc.id)
	}
}
