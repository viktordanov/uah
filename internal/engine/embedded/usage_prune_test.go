package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/usage/tokstats"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Put historical usage in the covered prefix before creating a real
// checkpoint. Its byte offsets and digest must become stale after pruning.
func TestPruneUsageBeforeCheckpoint(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "before summary"}, fakellm.Reply{Text: "SUMMARY"},
		fakellm.Reply{Commands: []string{"echo once >> count"}}, fakellm.Reply{Text: "after summary"})
	dir := filepath.Join(e.StateDir, "sessions")
	open := func(id string) (*session.Session, *events) {
		t.Helper()
		s, err := session.Open(t.Context(), e.compacting(0), session.Options{
			ID: id, Resumed: id != "", Settings: e.settings(), SessionsDir: dir, Source: session.SourceRun,
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })

		return s, &events{t: t, s: s}
	}
	s, ev := open("")
	ask(t, s, ev, "old request")
	id := s.ID()
	require.NoError(t, s.Close())
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		require.NoError(t, err)

		return b
	}
	const items = `"items":{"msg":{"input_tokens":42}},`
	const tools = `"request_fields":{"tools":{"input_tokens":7}}`
	const start = `"Raw":{"input_tokens":`
	const old = `"Raw":{"attribution":{` + items + tools + `},"input_tokens":`
	history := filepath.Join(dir, id+".session.jsonl")
	b := read(history)
	require.Equal(t, 1, bytes.Count(b, []byte(start)))
	require.NoError(t, os.WriteFile(history, bytes.Replace(b, []byte(start), []byte(old), 1), 0600))
	s, ev = open(id)
	require.NoError(t, s.Compact())
	ask(t, s, ev, "recent request")
	require.NoError(t, s.Close())

	checkpoint := filepath.Join(dir, id+".checkpoint.json")
	seed := read(checkpoint)
	runs, err := session.Load(e.StateDir, id)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	stats, err := tokstats.Collect(t.Context(), e.StateDir)
	require.NoError(t, err)
	require.Len(t, stats, 3)
	report, err := session.PruneUsage(t.Context(), e.StateDir, session.UsagePolicy{Delete: true})
	require.NoError(t, err)
	require.Equal(t, int64(len(items)), report.Removed)
	require.Equal(t, seed, read(checkpoint))
	require.True(t, bytes.Contains(read(history), []byte(tools)))
	after, err := session.Load(e.StateDir, id)
	require.NoError(t, err)
	require.Equal(t, runs, after)
	counts, err := tokstats.Collect(t.Context(), e.StateDir)
	require.NoError(t, err)
	require.Equal(t, stats, counts)

	calls := e.llm.Requests()
	require.Len(t, calls, 4)
	require.NotEmpty(t, calls[3].CallIDs)
	require.NoError(t, e.compacting(0).Fork(t.Context(), id, "child", calls[3].CallIDs[0]))
	e.llm.Script(fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "fork"})
	for _, target := range []string{id, "child"} {
		s, ev = open(target)
		ask(t, s, ev, "continue")
		require.NoError(t, s.Close())
	}
	resumed := e.llm.Requests()[len(calls):]
	require.Len(t, resumed, 2)
	for _, req := range resumed {
		require.Contains(t, req.UserTexts, summaryText("SUMMARY"))
		require.Contains(t, req.UserTexts, "recent request")
	}
	require.Equal(t, "once\n", string(read(filepath.Join(e.Workspace, "count"))))
}
