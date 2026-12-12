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
