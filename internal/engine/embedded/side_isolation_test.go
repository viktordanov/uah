package embedded_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestSideSessionCloseCancelsPendingQuestion(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	e := newEnv(t, fakellm.Reply{Gate: gate, Text: "late answer"})
	defer close(gate)
	s, _ := e.open(t, e.embedded(), "")
	done := make(chan error, 1)
	ctx := t.Context()
	go func() {
		_, err := s.AskSide(ctx, engine.SideInput{Question: "transient"})
		done <- err
	}()
	waitSeen(t, e.llm, 1)
	require.NoError(t, s.Close())
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("closing the session left a side request running")
	}
}

// Use the same embedded engine and event logs that supply real resumes,
// forks, compaction, the search index and session exports.
func TestSideIsolationAfterCompactionResumeAndFork(t *testing.T) {
	t.Parallel()

	const marker = "btw-only-671ad8"
	e := newEnv(t,
		fakellm.Reply{Commands: []string{"echo first"}}, fakellm.Reply{Text: "main reply"},
		fakellm.Reply{Text: marker + " reply"}, fakellm.Reply{Text: marker + " next"},
		fakellm.Reply{Fail: 400, FailBody: marker + " echo"},
		fakellm.Reply{Text: "main summary"},
		fakellm.Reply{Commands: []string{"echo after"}}, fakellm.Reply{Text: "after summary"},
		fakellm.Reply{Text: "continued in child"}, fakellm.Reply{Text: "resumed main"},
	)
	ctx := t.Context()
	eng := e.compacting(0)
	s, events := e.open(t, eng, "")
	ask(t, s, events, "first main")
	input := engine.SideInput{Question: marker + " question"}
	answer, err := s.AskSide(ctx, input)
	require.NoError(t, err)
	require.Equal(t, marker+" reply", answer)
	input.Pairs = []engine.SideMessage{{Text: input.Question}, {Assistant: true, Text: answer}}
	input.Question = marker + " follow-up"
	answer, err = s.AskSide(ctx, input)
	require.NoError(t, err)
	require.Equal(t, marker+" next", answer)
	answer, err = s.AskSide(ctx, engine.SideInput{Question: marker + " failed"})
	require.Error(t, err)
	require.NotContains(t, err.Error(), marker)
	require.Empty(t, answer)

	require.NoError(t, s.Compact())
	ask(t, s, events, "after compaction")
	id := s.ID()
	require.NoError(t, s.Close())
	requests := e.llm.Requests()
	require.Len(t, requests, 8)
	calls := requests[7].CallIDs
	require.NotEmpty(t, calls)
	require.NoError(t, eng.Fork(ctx, id, "child", calls[len(calls)-1]))
	for _, sessionID := range []string{"child", id} {
		resumed, events := e.open(t, e.compacting(0), sessionID)
		ask(t, resumed, events, "continue")
		require.NoError(t, resumed.Close())
		runs, err := store.Load(ctx, e.StateDir, sessionID)
		require.NoError(t, err)
		require.NotEmpty(t, runs)
		transcript, err := json.Marshal(runs)
		require.NoError(t, err)
		require.False(t, bytes.Contains(transcript, []byte(marker)), sessionID)
	}
	requests = e.llm.Requests()
	require.Len(t, requests, 10)
	for i, r := range requests {
		raw, err := json.Marshal(r.Input)
		require.NoError(t, err)
		if i >= 2 && i <= 4 {
			require.Contains(t, string(raw), marker)
			require.Empty(t, r.Tools)
			require.Empty(t, r.ToolOutputs)
			require.Empty(t, r.CacheKey)
			continue
		}
		require.False(t, bytes.Contains(raw, []byte(marker)), "main request %d", i)
	}
	index, err := store.Open(ctx, e.StateDir)
	require.NoError(t, err)
	hits, err := index.Search(ctx, marker)
	require.NoError(t, err)
	require.Empty(t, hits)
	require.NoError(t, index.Close())
	for _, root := range []string{e.StateDir, e.Workspace} {
		require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			raw, err := os.ReadFile(path)
			require.False(t, bytes.Contains(raw, []byte(marker)), path)
			return err
		}))
	}
}
