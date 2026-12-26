package embedded_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestCheckpointRequestEqualsFullReplay(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Commands: []string{"echo ran >> checkpoint-once"}}, fakellm.Reply{Commands: []string{"echo recent"}}, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "next"})
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	fresh := func() *embedded.Engine {
		return embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, EffortUpdates: true, Compaction: compaction.Settings{KeepCalls: 1}})
	}
	s, ev := e.open(t, fresh(), "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	base := filepath.Join(e.StateDir, "sessions", id)
	read := func(p string) []byte { t.Helper(); b, err := os.ReadFile(p); require.NoError(t, err); return b }
	write := func(p string, b []byte) { t.Helper(); require.NoError(t, os.WriteFile(p, b, 0o600)) }
	log, side, summary := base+".session.jsonl", base+".checkpoint.json", base+".compaction.jsonl"
	original, saved, records := read(log), read(side), read(summary)
	run := func(hit bool) fakellm.Request {
		t.Helper()
		s, ev := e.open(t, fresh(), id)
		ask(t, s, ev, "third")
		require.NoError(t, s.Close())
		launches := hits()
		require.Equal(t, hit, launches[len(launches)-1])
		requests := e.llm.Requests()
		return requests[len(requests)-1]
	}
	fast := run(true)
	require.Equal(t, []string{"first", summaryText("SUMMARY"), "second", "third"}, fast.UserTexts)
	require.Equal(t, []string{"call-2-0"}, fast.CallIDs)
	require.Len(t, fast.ToolOutputs, 1)
	require.Contains(t, fast.ToolOutputs[0], "recent")
	for _, name := range []string{"missing", "torn", "torn-log", "new-summary", "rewind"} {
		t.Run(name, func(t *testing.T) {
			write(log, original)
			write(side, saved)
			write(summary, records)
			switch name {
			case "missing":
				require.NoError(t, os.Remove(side))
			case "torn":
				write(side, saved[:len(saved)/2])
			case "torn-log":
				write(log, append(original, []byte(`{"type":"item"`)...))
			case "new-summary":
				write(summary, append(records, '\n'))
			case "rewind":
				write(base+".rewind.jsonl", []byte(`{"from":`))
			}
			fallback := run(false)
			require.Equal(t, fast, fallback)
		})
	}
	require.Equal(t, "ran\n", string(read(filepath.Join(e.Workspace, "checkpoint-once"))))
}

func TestCheckpointRecompactionPreservesOriginalBoundaries(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "answer one"}, fakellm.Reply{Text: "ONE"}, fakellm.Reply{Text: "answer two"}, fakellm.Reply{Text: "TWO"}, fakellm.Reply{Text: "answer three"}, fakellm.Reply{Text: "answer four"})
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	s, ev = e.open(t, e.compacting(0), id)
	require.NoError(t, s.Compact())
	ask(t, s, ev, "third")
	require.NoError(t, s.Close())
	s, ev = e.open(t, e.compacting(0), id)
	ask(t, s, ev, "fourth")
	require.NoError(t, s.Close())
	require.Equal(t, []bool{false, false, true, true}, hits())
	requests := e.llm.Requests()
	require.Len(t, requests, 6)
	require.Equal(t, []string{"first", "second", summaryText("TWO"), "third", "fourth"}, requests[5].UserTexts)
	// Removing only the checkpoint must leave the new compaction usable.
	require.NoError(t, os.Remove(filepath.Join(e.StateDir, "sessions", id+".checkpoint.json")))
	s, ev = e.open(t, e.compacting(0), id)
	ask(t, s, ev, "fifth")
	require.Equal(t, []string{"first", "second", summaryText("TWO"), "third", "fourth", "fifth"}, e.llm.Requests()[6].UserTexts)
}

func TestCheckpointChangedAfterStoreOpen(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
	eng := e.compacting(0)
	s, ev := e.open(t, eng, "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	dir := filepath.Join(e.StateDir, "sessions")
	log := compaction.OpenLog(dir, id)
	saved, err := os.ReadFile(log.Path())
	require.NoError(t, err)
	for _, change := range []string{"remove", "empty", "torn", "corrupt", "replace", "rewind"} {
		t.Run(change, func(t *testing.T) {
			require.NoError(t, os.WriteFile(log.Path(), saved, 0o600))
			err := embedded.RecheckCheckpoint(t, eng, id, func() {
				switch change {
				case "remove":
					require.NoError(t, os.Remove(log.Path()))
				case "empty":
					require.NoError(t, os.Truncate(log.Path(), 0))
				case "torn":
					require.NoError(t, os.Truncate(log.Path(), int64(len(saved)-1)))
				case "corrupt":
					require.NoError(t, os.WriteFile(log.Path(), append([]byte("unreadable\n"), saved...), 0o600))
				case "replace":
					latest, _, err := log.Last()
					require.NoError(t, err)
					require.NotNil(t, latest)
					latest.Summary = "other summary"
					require.NoError(t, os.Remove(log.Path()))
					require.NoError(t, log.Append(*latest))
				case "rewind":
					require.NoError(t, compaction.OpenRewinds(dir, id).Append(compaction.Rewind{From: 1, To: 1, MessageID: "rewound"}))
				}
			})
			require.ErrorIs(t, err, compaction.ErrMismatch)
		})
	}
}
