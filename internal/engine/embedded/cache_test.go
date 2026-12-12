package embedded_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestEmbedded_CacheLeaseCoversIdleAndBackground(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	policy := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws}
	if _, err := policy.Wrap([]string{"/bin/sh"}); err != nil {
		t.Skipf("no sandbox here: %v", err)
	}
	const name = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad-d"
	script := `test "$GOCACHE" = keep && mkdir -p "$UAH_GO_CACHE/ba" && printf abc > "$UAH_GO_CACHE/ba/` + name + `" && sleep 30`
	args, err := json.Marshal(map[string]any{"command": script, "background": true})
	require.NoError(t, err)
	e := newEnv(t,
		fakellm.Reply{Escalated: []string{`echo "$UAH_GO_CACHE"`}},
		fakellm.Reply{Text: "denied"},
		shellCall("Bash", string(args)),
		fakellm.Reply{Text: "still running"},
	)
	e.Workspace = ws
	eng := embedded.New(embedded.Config{
		StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv,
		Sandbox: &policy, SandboxDir: filepath.Join(e.StateDir, "sandbox"),
		Env: sandbox.EnvPolicy{Inherit: "core", Set: map[string]string{"GOCACHE": "keep", session.GoCacheEnv: "/untrusted"}},
	})
	sessions := filepath.Join(e.StateDir, "sessions")
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings(), SessionsDir: sessions, Source: session.SourceRun})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	cache := session.GoCachePath(session.TempDir(sessions, s.ID()))
	ask(t, s, ev, "denied")
	assert.NoDirExists(t, cache, "denied approvals don't create caches")
	assert.NoFileExists(t, filepath.Join(sessions, s.ID()+".caches.json"))
	ask(t, s, ev, "background")
	payload := filepath.Join(cache, "ba", name)
	require.Eventually(t, func() bool {
		info, err := os.Stat(payload)
		return err == nil && info.Size() == 3
	}, 3*time.Second, 10*time.Millisecond)
	config := session.CachePolicy{Budget: new(int64), Delete: true}
	prune := func() session.CachePrune {
		out, err := session.PruneCaches(t.Context(), e.StateDir, config)
		require.NoError(t, err)
		require.Len(t, out.Caches, 1)
		return out
	}
	out := prune()
	assert.Zero(t, out.Removed)
	assert.Contains(t, out.Caches[0].Reason, "open session")
	assert.FileExists(t, payload)
	require.NoError(t, s.Close())
	// A resumed session that has submitted no turn has no runner lock.
	// Its open lease alone must still keep the cache safe.
	idle, err := session.Open(t.Context(), e.embedded(), session.Options{
		ID: s.ID(), Resumed: true, Settings: e.settings(), SessionsDir: sessions, Source: session.SourceRun,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = idle.Close() })
	assert.Zero(t, prune().Removed)
	require.NoError(t, idle.Close())
	assert.Equal(t, int64(3), prune().Removed)
	assert.NoFileExists(t, payload)
}
