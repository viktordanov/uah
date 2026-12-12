package embedded_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// An interactive clear is accepted before its replacement baseline has
// reached the engine. A close in that interval must carry the clear to
// the next run, together with any steer waiting behind it.
func TestPreparedContextCloseDuringClear(t *testing.T) {
	for _, action := range []string{"alone", "with steer"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			defer close(response)
			ok := fakellm.Reply{Text: "done"}
			e := newEnv(t, ok, fakellm.Reply{Text: "interrupted", Gate: response}, ok, ok)
			ruleFile(t, e.Workspace, "old/AGENTS.md", "obsolete scope")
			ruleFile(t, e.Workspace, "fresh/AGENTS.md", "post-clear scope")
			cfg, arm, wait, resume := gatedProbe(t, e)
			defer resume()
			dir := filepath.Join(e.StateDir, "sessions")
			open := func(id string) (*session.Session, *events) {
				t.Helper()
				s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
					ID: id, Resumed: id != "", Source: session.SourceTUI, SessionsDir: dir,
					Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
				})
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })

				return s, &events{t: t, s: s}
			}

			s, ev := open("")
			id := s.ID()
			send(t, s, ev, "read old/main.go")
			_, err := s.Submit("pause here")
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			ev.until("active turn", isA[core.TurnStarted])
			arm()
			require.NoError(t, s.Clear())
			wait()
			var queued []string
			if action == "with steer" {
				queued = []string{"read fresh/main.go"}
				_, err = s.SteerNow(queued[0])
				require.NoError(t, err)
			}

			// Close joins preparation workers. Wait for the run to be
			// interrupted before releasing the blocked preparation.
			closed := make(chan error, 1)
			go func() { closed <- s.Close() }()
			require.Equal(t, core.StatusInterrupted, ev.finished().Status)
			resume()
			require.NoError(t, <-closed)
			sidecar, found, err := session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			assert.True(t, sidecar.ClearPending)
			assert.Equal(t, queued, sidecar.Queued)

			s, ev = open(id)
			send(t, s, ev, "resume")
			require.NoError(t, s.Close())
			sidecar, found, err = session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			assert.False(t, sidecar.ClearPending)
			_, done := compactions(ev.all)
			if assert.Len(t, done, 1) {
				assert.Equal(t, compaction.TriggerClear, done[0].Trigger)
				assert.Empty(t, done[0].Err)
			}
			s, ev = open(id)
			send(t, s, ev, "again")
			started, done := compactions(ev.all)
			assert.Empty(t, started)
			assert.Empty(t, done)
			req := e.llm.Requests()
			require.Len(t, req, 4)
			assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "obsolete scope")
			want := append(queued, "resume")
			assert.Equal(t, want, req[2].UserTexts)
			assert.Equal(t, append(want, "again"), req[3].UserTexts)
			for _, r := range req[2:] {
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete scope")
				assert.Equal(t, len(queued), strings.Count(notes, "post-clear scope"))
			}
		})
	}
}
