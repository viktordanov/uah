package embedded_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A fork is self contained even when the parent goes away. Compare the
// input bytes to the old complete-copy path at exactly the same call.
func TestCheckpointBoundsTheFork(t *testing.T) {
	t.Parallel()
	for _, keep := range []int{0, 1, -1} {
		t.Run(fmt.Sprintf("keep=%d", keep), func(t *testing.T) {
			command := "echo recent"
			withFacts := keep < 0
			if withFacts {
				keep, command = 0, "exit 7"
			}
			e := newEnv(t,
				fakellm.Reply{Text: strings.Repeat("covered output ", 10000)},
				fakellm.Reply{Commands: []string{command}}, fakellm.Reply{Text: "before summary"},
				fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Commands: []string{"echo once >> parent-only"}}, fakellm.Reply{Text: "after fork point"},
			)
			cfg := embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, Compaction: compaction.Settings{KeepCalls: keep}, EffortUpdates: true}
			eng := embedded.New(cfg)
			s, ev := e.open(t, eng, "")
			ask(t, s, ev, "first")
			ask(t, s, ev, "second")
			require.NoError(t, s.Compact())
			ask(t, s, ev, "third")
			parent := s.ID()
			require.NoError(t, s.Close())
			requests := e.llm.Requests()
			require.Len(t, requests, 6)
			ids := requests[5].CallIDs
			require.NotEmpty(t, ids)
			call := ids[len(ids)-1]
			dir := filepath.Join(e.StateDir, "sessions")
			path := func(id string) string { return filepath.Join(dir, id+".session.jsonl") }
			read := func(p string) []byte { t.Helper(); b, err := os.ReadFile(p); require.NoError(t, err); return b }
			// Publication cannot use a pre-existing directory as a sidecar.
			blocked := compaction.OpenLog(dir, "blocked").Path()
			require.NoError(t, os.Mkdir(blocked, 0o700))
			require.ErrorIs(t, eng.Fork(t.Context(), parent, "blocked", call), fs.ErrExist)
			require.DirExists(t, blocked)
			require.NoFileExists(t, path("blocked"))
			require.NoError(t, eng.Fork(t.Context(), parent, "small", call))
			before, side := read(path("small")), read(compaction.OpenLog(dir, "small").Path())
			require.ErrorIs(t, eng.Fork(t.Context(), parent, "small", call), fs.ErrExist)
			require.Equal(t, before, read(path("small")))
			require.Equal(t, side, read(compaction.OpenLog(dir, "small").Path()))
			require.NoError(t, os.Remove(filepath.Join(dir, parent+".checkpoint.json")))
			require.NoError(t, eng.Fork(t.Context(), parent, "whole", call))
			small, whole := read(path("small")), read(path("whole"))
			t.Logf("bounded %d bytes, complete copy %d bytes", len(small), len(whole))
			if withFacts {
				require.Contains(t, string(side), "exit 7")
				require.Contains(t, string(small), "covered output")
			} else {
				require.Less(t, len(small), len(whole)/4)
				require.NotContains(t, string(small), "covered output")
			}
			require.NoError(t, os.Rename(path(parent), path(parent)+".away"))
			for _, id := range []string{"small", "whole"} {
				child, ev := e.open(t, embedded.New(cfg), id)
				ask(t, child, ev, "child work")
				require.NoError(t, child.Close())
			}
			requests = e.llm.Requests()
			require.Len(t, requests, 8)
			require.Equal(t, requests[7].Input, requests[6].Input)
			if !withFacts {
				require.Equal(t, []string{"first", "second", summaryText("SUMMARY"), "third", "child work"}, requests[6].UserTexts)
			}
			require.Len(t, requests[6].CallIDs, keep)
			require.Equal(t, "once\n", string(read(filepath.Join(e.Workspace, "parent-only"))))
		})
	}
}

func TestCheckpointForkAfterRewindingPastClear(t *testing.T) {
	t.Parallel()
	e := newEnv(t, fakellm.Reply{Text: "old answer"}, fakellm.Reply{Text: "abandoned"},
		fakellm.Reply{Commands: []string{"echo fork"}}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "child"})
	eng := e.compacting(0)
	s, ev := e.open(t, eng, "")
	first := send(t, s, ev, "old task")
	require.NoError(t, s.Clear())
	send(t, s, ev, "abandoned")
	require.NoError(t, s.Rewind(first))
	send(t, s, ev, "replacement")
	parent := s.ID()
	require.NoError(t, s.Close())
	requests := e.llm.Requests()
	ids := requests[len(requests)-1].CallIDs
	require.NotEmpty(t, ids)
	require.NoError(t, eng.Fork(t.Context(), parent, "child", ids[len(ids)-1]))
	child, events := e.open(t, eng, "child")
	ask(t, child, events, "child task")
	requests = e.llm.Requests()
	require.Equal(t, []string{"replacement", "child task"}, requests[len(requests)-1].UserTexts)
}

// The turn making the fork call is excluded from both children. Rewinding
// the child's first task must hold only the parent's pending input. Reopen
// after the cut, before a session can reinsert the held messages.
func TestCheckpointForkRewindKeepsInheritedSummary(t *testing.T) {
	t.Parallel()
	for _, updates := range []bool{false, true} {
		t.Run(fmt.Sprintf("effort_updates=%t", updates), func(t *testing.T) {
			e := newEnv(t,
				fakellm.Reply{Text: strings.Repeat("discarded text ", 5000)},
				fakellm.Reply{Text: "before"},
				fakellm.Reply{Text: "SUMMARY"},
				fakellm.Reply{Commands: []string{"echo once >> parent-count"}},
				fakellm.Reply{Text: "after"},
			)
			cfg := embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, EffortUpdates: updates}
			eng := embedded.New(cfg)
			s, ev := e.open(t, eng, "")
			ask(t, s, ev, "first")
			ask(t, s, ev, "second")
			require.NoError(t, s.Compact())
			ask(t, s, ev, "pending")
			id := s.ID()
			require.NoError(t, s.Close())
			reqs := e.llm.Requests()
			require.Len(t, reqs, 5)
			require.Len(t, reqs[4].CallIDs, 1)
			call := reqs[4].CallIDs[0]
			dir := filepath.Join(e.StateDir, "sessions")
			require.NoError(t, eng.Fork(t.Context(), id, "small", call))
			require.NoError(t, os.Remove(filepath.Join(dir, id+".checkpoint.json")))
			require.NoError(t, eng.Fork(t.Context(), id, "whole", call))
			size := func(child string) int64 {
				t.Helper()
				info, err := os.Stat(filepath.Join(dir, child+".session.jsonl"))
				require.NoError(t, err)
				return info.Size()
			}
			small, whole := size("small"), size("whole")
			t.Logf("bounded %d bytes, complete copy %d bytes", small, whole)
			require.Less(t, small, whole/4)
			var heldCounts []int
			for _, childID := range []string{"small", "whole"} {
				child, events := e.open(t, embedded.New(cfg), childID)
				task := send(t, child, events, "child task")
				require.NoError(t, child.Close())
				_, held, err := eng.Rewind(t.Context(), childID, task)
				require.NoError(t, err)
				heldCounts = append(heldCounts, len(held))
				child, events = e.open(t, embedded.New(cfg), childID)
				ask(t, child, events, "replacement")
				require.NoError(t, child.Close())
			}
			reqs = e.llm.Requests()
			require.Len(t, reqs, 9)
			require.Equal(t, []string{"first", "second", summaryText("SUMMARY"), "replacement"}, reqs[8].UserTexts)
			require.Equal(t, reqs[8].UserTexts, reqs[6].UserTexts)
			require.Equal(t, reqs[8].Input, reqs[6].Input)
			require.Equal(t, []int{1, 1}, heldCounts)
			data, err := os.ReadFile(filepath.Join(e.Workspace, "parent-count"))
			require.NoError(t, err)
			require.Equal(t, "once\n", string(data))
		})
	}
}
