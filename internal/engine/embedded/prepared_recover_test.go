package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Leave the accepted inputs durable, but not their clear or their answer.
func TestPreparedContextRecoverUnansweredClear(t *testing.T) {
	gate := make(chan struct{})
	defer close(gate)
	e := newEnv(t, fakellm.Reply{Text: "history"}, fakellm.Reply{Text: "canceled", Gate: gate}, fakellm.Reply{Text: "interrupted answer"}, fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "followup"})
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "old task")
	_, err := s.Submit("before marker")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	require.NoError(t, s.Clear())
	_, err = s.SteerNow("after marker")
	require.NoError(t, err)
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	path := filepath.Join(e.StateDir, "sessions", id)
	raw, err := os.ReadFile(path + ".session.jsonl")
	require.NoError(t, err)
	answer := bytes.Index(raw, []byte("interrupted answer"))
	require.Positive(t, answer)
	cut := bytes.LastIndexByte(raw[:answer], '\n') + 1
	require.Contains(t, string(raw[:cut]), "after marker")
	require.Contains(t, string(raw[:cut]), "uah-context-v1:clear-")
	require.NoError(t, os.WriteFile(path+".session.jsonl", raw[:cut], 0o600))
	require.NoError(t, os.WriteFile(path+".compaction.jsonl", nil, 0o600))
	want := []string{"before marker", "after marker"}
	for _, task := range []string{"resume", "again"} {
		s, ev = preparedSession(t, cfg, settings, id)
		send(t, s, ev, task)
		require.NoError(t, s.Close())
		want = append(want, task)
		req := e.llm.Requests()
		require.Equal(t, want, req[len(req)-1].UserTexts)
	}
}
