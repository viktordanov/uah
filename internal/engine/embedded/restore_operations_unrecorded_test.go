package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	runner "github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"

	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Take a snapshot from inside a real hook, after its side effect and
// before Translate can return the first status. The fixture lets the hook
// refuse the original command, then restarts from that exact snapshot.
func TestResumeUnrecordedPreToolEffect(t *testing.T) {
	syncs := embedded.WatchSyncs(t)
	e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	dir := filepath.Join(e.StateDir, "sessions")
	journal := filepath.Join(dir, id+".session.jsonl")
	read := func(t *testing.T, name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(e.Workspace, name))
		require.NoError(t, err)
		return data
	}
	// Start each provider at call-1-0, reused across three different turns.
	command := func(eng *embedded.Engine, cmd string) fakellm.Request {
		t.Helper()
		e.llm = fakellm.New(t, fakellm.Reply{Commands: []string{cmd}}, fakellm.Reply{Text: "done"})
		s, ev := e.open(t, eng, id)
		ask(t, s, ev, "run")
		require.NoError(t, s.Close())
		req := e.llm.Requests()
		require.Len(t, req, 2)
		return req[1]
	}
	completed := command(e.compacting(0), "echo first >> commands; echo known")
	require.Equal(t, []string{"known\n"}, completed.ToolOutputs)

	script := "echo hit >> hooks\n" +
		"if test -f allow-fresh; then exit 0; fi\n" +
		"cat '" + strings.ReplaceAll(journal, "'", "'\\''") + "' > before-status\n" +
		"echo stopped >&2; exit 2"
	hook, err := hooks.New([]hooks.Hook{{Event: hooks.PreToolUse, Matcher: "Bash", Source: hooks.SourceUser, Command: script}}, nil, e.Workspace)
	require.NoError(t, err)
	engine := func() *embedded.Engine {
		return embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, Hooks: hook})
	}
	blocked := command(engine(), "echo unexpected >> commands")
	require.Len(t, blocked.ToolOutputs, 2)
	require.Contains(t, blocked.ToolOutputs[1], "blocked by a PreToolUse hook")
	require.Equal(t, []string{"call-1-0", "call-1-0"}, blocked.CallIDs)
	prefix := read(t, "before-status")
	require.Contains(t, string(prefix), "unexpected")
	require.Contains(t, syncs(id+".session.jsonl"), int64(len(prefix)), "the response was synced before the hook ran")
	require.Equal(t, "hit\n", string(read(t, "hooks")))
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	var first *fakellm.Request
	for _, path := range []string{"checkpoint", "full"} {
		t.Run(path, func(t *testing.T) {
			require.NoError(t, os.WriteFile(journal, prefix, 0o600))
			if path == "full" {
				require.NoError(t, os.Remove(filepath.Join(dir, id+".checkpoint.json")))
			}
			before := string(read(t, "hooks"))
			for i := range 2 {
				e.llm = fakellm.New(t, fakellm.Reply{Text: "resumed"})
				s, ev := e.open(t, engine(), id)
				ask(t, s, ev, "resume")
				require.NoError(t, s.Close())
				launches := hits()
				require.NotEmpty(t, launches)
				require.Equal(t, path == "checkpoint", launches[len(launches)-1])
				after := string(read(t, "hooks"))
				t.Logf("hook count before %d, after %d", strings.Count(before, "hit\n"), strings.Count(after, "hit\n"))
				require.Equal(t, before, after, "a resumed call cannot rerun the hook")
				require.Equal(t, "first\n", string(read(t, "commands")))
				requests := e.llm.Requests()
				require.Len(t, requests, 1)
				req := requests[0]
				require.Equal(t, blocked.CallIDs, req.CallIDs)
				require.Len(t, req.ToolOutputs, 2)
				require.Equal(t, completed.ToolOutputs[0], req.ToolOutputs[0])
				require.Contains(t, req.ToolOutputs[1], "outcome is unknown")
				if i == 0 {
					if first == nil {
						first = &req
					} else {
						require.Equal(t, *first, req)
					}
				}
			}
			verifyInterruptedStatus(t, dir, runner.ID(id))
		})
	}
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "allow-fresh"), nil, 0o600))
	fresh := command(engine(), "echo fresh >> commands; echo new")
	require.Equal(t, "hit\nhit\n", string(read(t, "hooks")))
	require.Equal(t, "first\nfresh\n", string(read(t, "commands")))
	require.Equal(t, []string{"call-1-0", "call-1-0", "call-1-0"}, fresh.CallIDs)
	require.Len(t, fresh.ToolOutputs, 3)
	require.Equal(t, "known\n", fresh.ToolOutputs[0])
	require.Contains(t, fresh.ToolOutputs[1], "outcome is unknown")
	require.Equal(t, "new\n", fresh.ToolOutputs[2])
}

func verifyInterruptedStatus(t *testing.T, dir string, id runner.ID) {
	t.Helper()
	store, err := localfile.New(dir)
	require.NoError(t, err)
	page, err := store.Items(t.Context(), id, sessionstore.BeforeFirst, 100)
	require.NoError(t, err)
	require.False(t, page.More)
	n := 0
	for _, item := range page.Items {
		status, ok := item.Data.(sessionstore.ToolCallStatus)
		if !ok || !strings.Contains(status.Status.Error, "outcome is unknown") {
			continue
		}
		n++
		require.Equal(t, "call-1-0", status.CallID)
		require.Empty(t, status.Status.WaitingFor)
		require.Empty(t, status.Operations)
	}
	require.Equal(t, 1, n)
	state, err := store.Resume(t.Context(), id)
	require.NoError(t, err)
	require.Empty(t, state.Operations)
}
