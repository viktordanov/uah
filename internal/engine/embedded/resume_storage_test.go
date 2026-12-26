package embedded_test

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A checkpoint and a scrollback cursor can both survive reclamation.
// Use exactly one valid, three-byte Go data entry in a disposable home.
func TestCheckpointAfterCachePrune(t *testing.T) {
	const name = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad-d"
	command := `mkdir -p "$UAH_GO_CACHE/ba" && printf abc > "$UAH_GO_CACHE/ba/` + name + `" && echo once >> attempts`
	e := newEnv(t, fakellm.Reply{Commands: []string{command}}, fakellm.Reply{Text: "created"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "next"})
	t.Setenv("UAH_HOME", e.StateDir)
	cfg := preparedConfig(e)
	root := e.StateDir
	dir := filepath.Join(root, "sessions")
	ctx := t.Context()
	s, err := session.Open(ctx, embedded.New(cfg), session.Options{Settings: e.settings().WithMode(approval.ModeWorkspace), SessionsDir: dir, Source: session.SourceRun})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	ruleFile(t, e.Workspace, "api/AGENTS.md", "keep the live rule")
	const typed = "inspect **api/main.go**"
	_, err = s.SendWithContext(typed+"\n\nhookonly/output.txt", len(typed), session.SendAfterRun)
	require.NoError(t, err)
	ev.finished()
	ev.idle()
	require.NoError(t, s.Compact())
	send(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	cache := session.GoCachePath(session.TempDir(dir, id))
	payload := filepath.Join(cache, "ba", name)
	require.Equal(t, "abc", string(crossRead(t, payload)))
	before := map[string][]byte{}
	for _, suffix := range []string{".session.jsonl", ".compaction.jsonl", ".checkpoint.json"} {
		file := filepath.Join(dir, id+suffix)
		before[file] = crossRead(t, file)
	}
	all, err := store.Load(ctx, root, id)
	require.NoError(t, err)
	require.Len(t, all, 2)
	page, err := store.Recent(ctx, root, id, 1)
	require.NoError(t, err)
	require.Equal(t, all[1:], page.Runs)
	require.Equal(t, 1, page.Older.Len())
	require.Equal(t, all[0].Record.Result.Stats.Tokens, page.OlderStats.Tokens)
	policy := session.CachePolicy{Budget: new(int64)}
	preview, err := session.PruneCaches(ctx, root, policy)
	require.NoError(t, err)
	require.True(t, preview.DryRun)
	require.Equal(t, int64(3), preview.Selected)
	require.FileExists(t, payload)
	policy.Delete = true
	removed, err := session.PruneCaches(ctx, root, policy)
	require.NoError(t, err)
	require.Equal(t, int64(3), removed.Removed)
	require.NoFileExists(t, payload)
	for file, data := range before {
		require.Equal(t, data, crossRead(t, file))
	}
	older, err := page.Older.Previous(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, all[:1], older.Runs)
	require.Zero(t, older.Older.Len())
	ruleFile(t, e.Workspace, "api/AGENTS.md", "changed after pruning")
	ruleFile(t, e.Workspace, "hookonly/AGENTS.md", "must not be selected by a hook")
	compareCheckpoint(t, e, id, 1, func(_ bool) {
		e.llm.Script(fakellm.Reply{Text: "done"})
		next, events := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), id)
		send(t, next, events, "continue")
		require.NoError(t, next.Close())
		req := e.llm.Requests()
		require.Len(t, req, 1)
		require.Contains(t, req[0].UserTexts, summaryText("SUMMARY"))
		notes := strings.Join(req[0].DeveloperTexts, "\n")
		require.Equal(t, 1, strings.Count(notes, "changed after pruning"))
		require.NotContains(t, notes, "must not be selected by a hook")
		require.Equal(t, "once\n", string(crossRead(t, filepath.Join(e.Workspace, "attempts"))))
		require.NoFileExists(t, payload)
	})
}

func TestCheckpointActiveClear(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"answered", "superseded"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			first := fakellm.Reply{Text: "superseded", Gate: gate}
			if action == "answered" {
				first = fakellm.Reply{Commands: []string{"echo live"}, Gate: gate}
			}
			e := newEnv(t, first, fakellm.Reply{Text: "ok"}, fakellm.Reply{Text: "later"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := openInteractivePrepared(t, cfg, settings)
			_, err := s.Submit("read api/task.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			require.NoError(t, s.Clear())
			if action == "answered" {
				finish()
			} else {
				_, err = s.SteerNow("check tests too")
				require.NoError(t, err)
			}
			ev.finished()
			ev.idle()
			// The response that decides the clear is now neither the
			// latest response nor part of the uncompressed tail.
			send(t, s, ev, "unrelated")
			require.NoError(t, s.Compact())
			send(t, s, ev, "after")
			id := s.ID()
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "api/AGENTS.md", "this path survived")
			compareCheckpoint(t, e, id, 1, func(_ bool) {
				e.llm.Script(fakellm.Reply{Text: "done"})
				next, events := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
				send(t, next, events, "continue")
				require.NoError(t, next.Close())
				req := e.llm.Requests()
				require.Len(t, req, 1)
				require.Contains(t, req[0].UserTexts, summaryText("SUMMARY"))
				notes := strings.Join(req[0].DeveloperTexts, "\n")
				require.Equal(t, action == "superseded", strings.Contains(notes, "this path survived"))
			})
		})
	}
}

// Moving a checkpoint must retire old scopes before delivering new
// project instructions. Repeat the compaction and reopen from both
// snapshots so an earlier relative mention cannot silently return.
func TestCheckpointWorkspaceMove(t *testing.T) {
	t.Parallel()

	ok := fakellm.Reply{Text: "ok"}
	summary := fakellm.Reply{Text: "SUMMARY"}
	e := newEnv(t, ok, summary, ok)
	ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "edit api/main.go")
	require.NoError(t, s.Compact())
	send(t, s, ev, "next")
	id := s.ID()
	require.NoError(t, s.Close())

	e.Workspace = t.TempDir()
	ruleFile(t, e.Workspace, "AGENTS.md", "current project rules")
	ruleFile(t, e.Workspace, "api/AGENTS.md", "unrelated policy")
	compareCheckpoint(t, e, id, 3, func(hit bool) {
		e.llm.Script(ok, summary, ok, ok)
		settings := e.settings().WithMode(approval.ModeWorkspace)
		cfg := preparedConfig(e)
		s, ev := preparedSession(t, cfg, settings, id)
		send(t, s, ev, "continue")
		require.NoError(t, s.Compact())
		send(t, s, ev, "compact again")
		require.NoError(t, s.Close())
		crossCheckpoint(t, e, id, hit)
		s, ev = preparedSession(t, cfg, settings, id)
		send(t, s, ev, "unrelated")
		require.NoError(t, s.Close())
		requests := e.llm.Requests()
		require.Len(t, requests, 4)
		for _, i := range []int{0, 2, 3} {
			notes := strings.Join(requests[i].DeveloperTexts, "\n")
			require.NotContains(t, notes, "unrelated policy")
			require.Contains(t, notes, "current project rules")
			if i == 0 {
				require.Contains(t, notes, "Earlier workspace and directory instructions no longer apply.")
			} else {
				require.NotContains(t, notes, "original policy")
			}
		}
	})
}

// The active answer can finish the run after the replacement context
// is saved but before a clear reaches the compaction log.
func TestCheckpointTerminalClear(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "at boundary"}, fakellm.Reply{Text: "old answer", Gate: gate})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "old pending policy")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "before clear")
	require.NoError(t, s.Compact())
	send(t, s, ev, "after summary")
	_, err := s.Submit("inspect api/old.go")
	require.NoError(t, err)
	waitSeen(t, e.llm, 4)
	require.NoError(t, s.Clear())
	finish()
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	compareCheckpoint(t, e, id, 2, func(hit bool) {
		for i, task := range []string{"new request", "follow up"} {
			if i > 0 {
				crossCheckpoint(t, e, id, hit)
			}
			e.llm.Script(fakellm.Reply{Text: "done"})
			next, events := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
			send(t, next, events, task)
			require.NoError(t, next.Close())
			req := e.llm.Requests()
			require.Len(t, req, i+1)
			require.Equal(t, []string{"new request", "follow up"}[:i+1], req[i].UserTexts)
			require.NotContains(t, strings.Join(req[i].DeveloperTexts, "\n"), "old pending policy")
		}
	})
}
