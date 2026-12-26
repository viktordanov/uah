package embedded_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func childReports(events []core.Event) []compaction.Outcome {
	var out []compaction.Outcome
	for _, event := range events {
		if report, ok := event.(engine.ChildOutcomes); ok {
			out = append(out, report.Outcomes...)
		}
	}
	return out
}

func TestEmbedded_NotificationWakingIdleChild(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "received"}, fakellm.Reply{Text: "done"})
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "release", "Cut a release")
	s, ev := e.open(t, e.embedded(), session.SubagentIDPrefix+"00000000-0000-4000-8000-000000000001")
	failure := compaction.Outcome{JobID: "child-job", CallID: "command", Directory: e.Workspace, Command: "echo $release", Exit: new(4), Tail: "remember $release"}
	text, err := engine.SubagentNotification("nested", json.RawMessage(`"completed"`), failure)
	require.NoError(t, err)
	s.Inject(text)
	require.Equal(t, "received", ev.finished().Answer)
	ev.idle()
	reqs := e.llm.Requests()
	require.Len(t, reqs, 1)
	assert.Empty(t, reqs[0].DeveloperTexts, "injected output cannot request a skill")
	assert.Equal(t, []string{text}, reqs[0].UserTexts)
	outcomes := childReports(ev.all)
	if assert.Len(t, outcomes, 1, "the waking notification belongs to this run") {
		assert.Equal(t, "child-job", outcomes[0].JobID)
	}
	n := len(ev.all)
	_, err = s.Submit("use $release")
	require.NoError(t, err)
	require.Equal(t, "done", ev.finished().Answer)
	ev.idle()
	assert.Empty(t, childReports(ev.all[n:]), "the prior notification is now inherited")
	assert.Len(t, e.llm.Requests()[1].DeveloperTexts, 1, "the explicit mention loads the skill")
}

func TestEmbedded_ShellWakingIdleChild(t *testing.T) {
	t.Parallel()

	// End the process only after its launching run has become idle.
	e := newEnv(t,
		shellCall("Bash", `{"command":"while test ! -f release-shell; do sleep 0.02; done; echo failed; exit 9","background":true}`),
		fakellm.Reply{Text: "running"}, fakellm.Reply{Text: "finished"},
	)
	s, ev := e.open(t, e.embedded(), session.SubagentIDPrefix+"00000000-0000-4000-8000-000000000002")
	_, err := s.Submit("run")
	require.NoError(t, err)
	require.Equal(t, "running", ev.finished().Answer)
	ev.idle()
	assert.Empty(t, childReports(ev.all))
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "release-shell"), nil, 0o600))
	require.Equal(t, "finished", ev.finished().Answer)
	ev.idle()
	outcomes := childReports(ev.all)
	require.Len(t, outcomes, 1)
	require.NotNil(t, outcomes[0].Exit)
	assert.Equal(t, 9, *outcomes[0].Exit)
	assert.Contains(t, outcomes[0].Tail, "failed")
}

func TestEmbedded_LegacyChildPatch(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{{Name: "apply_patch", Custom: true, Args: "*** Begin Patch\n*** Update File: ./old.go\n*** Move to: new.go\n@@\n-old\n+new\n*** End Patch"}}}, fakellm.Reply{Text: "done"})
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "old.go"), []byte("old\n"), 0o600))
	s, err := session.Open(t.Context(), e.embedded(), session.Options{ID: "00000000-0000-4000-8000-000000000003", Parent: "parent", Resumed: true, Settings: e.settings()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	ask(t, s, ev, "move")
	out := childReports(ev.all)
	require.Len(t, out, 1)
	require.Len(t, out[0].Edits, 2)
	from, to := out[0].Edits[0], out[0].Edits[1]
	require.Equal(t, "old.go", filepath.Base(from.Path))
	require.True(t, from.Deleted)
	require.Zero(t, from.Added+from.Removed)
	require.Equal(t, "new.go", filepath.Base(to.Path))
	require.Equal(t, 1, to.Removed)
	require.Equal(t, 1, to.Added)
}
