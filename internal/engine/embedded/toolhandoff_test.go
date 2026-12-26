package embedded_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A symlink loop in the effort sidecar fails startup after openStore
// has committed the waking input, but before the coordinator can start.
func TestEmbedded_ToolHandoffFailedStartup(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"retry", "reopen"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "retried"}, fakellm.Reply{Text: "after"}, fakellm.Reply{Text: "rewound"})
			dir := filepath.Join(e.StateDir, "sessions")
			opts := session.Options{ID: session.NewSubagentID(), Source: session.SourceSubagent, Parent: "owner", SessionsDir: dir, Settings: e.settings()}
			open := func() (*session.Session, *events) {
				cfg := preparedConfig(e)
				cfg.EffortUpdates = true
				s, err := session.Open(t.Context(), embedded.New(cfg), opts)
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })
				return s, &events{t: t, s: s}
			}
			s, ev := open()
			note := func(f compaction.Outcome) string {
				text, err := engine.SubagentNotification("nested", json.RawMessage(`"completed"`), f)
				require.NoError(t, err)
				return text
			}
			old := note(compaction.Outcome{JobID: "before", CallID: "old", Command: "build", Directory: e.Workspace, Exit: new(2)})
			s.Inject(old)
			require.Equal(t, "before", ev.finished().Answer)
			ev.idle()
			require.Len(t, childReports(ev.all), 1)

			blocker := filepath.Join(dir, s.ID()+".effortupdates.json")
			require.NoError(t, os.Symlink(filepath.Base(blocker), blocker))
			failure := note(compaction.Outcome{JobID: "retry-failure", CallID: "failed", Command: "check", Directory: e.Workspace, Exit: new(1)})
			edit := note(compaction.Outcome{JobID: "retry-edit", CallID: "edit", Directory: e.Workspace, Edits: []compaction.FileChange{{Path: "new.go", Added: 3}}})
			for _, text := range []string{failure, edit, failure} {
				n := len(ev.all)
				_, live := s.Inject(text)
				require.True(t, live)
				got := ev.until("failed startup", func(event core.Event) bool {
					notice, ok := event.(session.Notice)
					return ok && notice.StartFailed
				}).(session.Notice)
				require.Contains(t, got.Message, "effort updates")
				ev.idle()
				require.Empty(t, childReports(ev.all[n:]))
				require.Len(t, e.llm.Requests(), 1)
			}
			log, err := os.ReadFile(filepath.Join(dir, s.ID()+".session.jsonl"))
			require.NoError(t, err)
			require.Contains(t, string(log), "retry-failure")
			require.Contains(t, string(log), "retry-edit")
			require.NoError(t, os.Remove(blocker))
			if mode == "reopen" {
				require.NoError(t, s.Close())
				opts.Resumed = true
				s, ev = open()
			}
			n := len(ev.all)
			pasted := send(t, s, ev, failure) // same text pasted as the user's own message
			reports := childReports(ev.all[n:])
			require.Len(t, reports, 2)
			require.Equal(t, "retry-failure", reports[0].JobID)
			require.Equal(t, "retry-edit", reports[1].JobID)
			for _, event := range ev.all[n:] {
				_, failed := event.(session.InputFailed)
				require.False(t, failed)
			}
			reqs := e.llm.Requests()
			require.Len(t, reqs, 2)
			require.Equal(t, []string{old, failure, edit, failure, failure}, reqs[1].UserTexts)
			original := deliveredWakes(ev.all[n:])
			require.Len(t, original, 3)
			require.NotEqual(t, original[0], original[2], "identical notifications can have distinct IDs")
			n = len(ev.all)
			ask(t, s, ev, "again")
			require.Empty(t, childReports(ev.all[n:]), "the recovered events were already handed off")
			if mode == "reopen" {
				require.NoError(t, s.Rewind(pasted))
				ev.until("rewound", isA[engine.Rewound])
				require.NoError(t, s.Close())
				sc, _, err := session.ReadSidecar(dir, opts.ID)
				require.NoError(t, err)
				require.Equal(t, []string{failure, edit, failure}, sc.Held)
				require.Len(t, sc.HeldIDs, 3)
				for _, id := range sc.HeldIDs {
					require.NotContains(t, original, id)
				}
				s, ev = open()
				ask(t, s, ev, "edited")
				require.Equal(t, sc.HeldIDs, deliveredWakes(ev.all))
				require.Len(t, childReports(ev.all), 2, "only the new post-rewind receipts")
				require.Equal(t, []string{old, failure, edit, failure, "edited"}, e.llm.Requests()[3].UserTexts)
			}
		})
	}
}

func deliveredWakes(events []core.Event) []string {
	var ids []string
	for _, ev := range events {
		if m, ok := ev.(core.UserMessage); ok && strings.HasPrefix(m.ID, session.InjectedIDPrefix) {
			ids = append(ids, m.ID)
		}
	}
	return ids
}

// A failed startup saved a notification after a completed turn. The
// retry must still announce that notification once, but a live clear
// before its answer must not reach back into the completed turn.
func TestPreparedContextClearRetriedNotification(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	defer close(gate)
	ok := fakellm.Reply{Text: "done"}
	e := newEnv(t, ok, fakellm.Reply{Text: "superseded", Gate: gate}, ok, ok)
	dir := filepath.Join(e.StateDir, "sessions")
	opts := session.Options{ID: session.NewSubagentID(), Source: session.SourceSubagent, Parent: "owner", SessionsDir: dir, Settings: e.settings()}
	cfg := preparedConfig(e)
	cfg.EffortUpdates = true
	open := func() (*session.Session, *events) {
		s, err := session.Open(t.Context(), embedded.New(cfg), opts)
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })

		return s, &events{t: t, s: s}
	}
	s, ev := open()
	send(t, s, ev, "already answered")
	blocker := filepath.Join(dir, s.ID()+".effortupdates.json")
	require.NoError(t, os.Symlink(filepath.Base(blocker), blocker))
	note, err := engine.SubagentNotification("nested", json.RawMessage(`"completed"`),
		compaction.Outcome{JobID: "retry", CallID: "failed", Command: "check", Directory: e.Workspace, Exit: new(1)})
	require.NoError(t, err)
	_, live := s.Inject(note)
	require.True(t, live)
	ev.until("failed startup", func(event core.Event) bool {
		notice, ok := event.(session.Notice)
		return ok && notice.StartFailed
	})
	ev.idle()
	require.NoError(t, os.Remove(blocker))
	n := len(ev.all)
	_, err = s.Submit("pending")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	journalLiveClear(t, s, ev)
	_, err = s.SteerNow("continue")
	require.NoError(t, err)
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	require.Len(t, deliveredWakes(ev.all[n:]), 1)
	require.NoError(t, s.Close())
	opts.Resumed = true
	s, ev = open()
	send(t, s, ev, "resumed")
	reqs := e.llm.Requests()
	require.Len(t, reqs, 4)
	require.Equal(t, []string{"already answered", note, "pending"}, reqs[1].UserTexts)
	require.Equal(t, []string{note, "pending", "continue"}, reqs[2].UserTexts)
	require.Equal(t, []string{note, "pending", "continue", "resumed"}, reqs[3].UserTexts)
}
