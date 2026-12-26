package embedded_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/testing/fakellm"
)

// The interrupted task is in the tail of a durable summary. The
// empty separator for an idle clear must work on both replay paths.
func TestCheckpointIdleClearWithoutPreparation(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	defer close(gate)
	e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "canceled", Gate: gate})
	cfg := preparedConfig(e)
	cfg.ContextPreparation = false
	s, ev := clearSession(t, e, cfg)("")
	send(t, s, ev, "prior")
	require.NoError(t, s.Compact())
	_, err := s.Submit("interrupted")
	require.NoError(t, err)
	waitSeen(t, e.llm, 3)
	id := s.ID()
	require.NoError(t, s.Close())
	compareCheckpoint(t, e, id, 1, func(_ bool) {
		e.llm.Script(fakellm.Reply{Text: "done"})
		next, events := clearSession(t, e, cfg)(id)
		require.NoError(t, next.Clear())
		send(t, next, events, "fresh")
		require.NoError(t, next.Close())
		got := e.llm.Requests()
		require.Len(t, got, 1)
		require.Equal(t, []string{"fresh"}, got[0].UserTexts)
		require.Empty(t, got[0].DeveloperTexts)
	})
}

// No baseline was written for this clear. A summary after it becomes
// the checkpoint, then the sidecar reverts to the pending request.
func TestCheckpointLostClearAcknowledgement(t *testing.T) {
	t.Parallel()

	ok := fakellm.Reply{Text: "done"}
	e := newEnv(t, ok, ok, fakellm.Reply{Text: "SUMMARY"}, ok)
	cfg := preparedConfig(e)
	cfg.ContextPreparation = false
	open := clearSession(t, e, cfg)
	s, ev := open("")
	id := s.ID()
	send(t, s, ev, "forget this")
	require.NoError(t, s.Clear())
	require.NoError(t, s.Close())
	dir := filepath.Join(e.StateDir, "sessions")
	path := filepath.Join(dir, id+".uah.json")
	pending := crossRead(t, path)
	require.Contains(t, string(pending), "clear_pending")

	s, ev = open(id)
	send(t, s, ev, "keep first")
	require.NoError(t, s.Compact())
	send(t, s, ev, "keep second")
	require.NoError(t, s.Close())
	records, bad, err := compaction.OpenLog(dir, id).Records()
	require.NoError(t, err)
	require.Zero(t, bad)
	require.Len(t, records, 2)
	require.NotEmpty(t, records[0].ClearID)
	require.Empty(t, records[0].ClearBaseline)
	require.Equal(t, records[0].ClearID, records[1].ClearID)
	compareCheckpoint(t, e, id, 1, func(_ bool) {
		require.NoError(t, os.WriteFile(path, pending, 0o600))
		e.llm.Script(ok)
		next, events := clearSession(t, e, preparedConfig(e))(id)
		send(t, next, events, "resume")
		require.NoError(t, next.Close())
		_, done := compactions(events.all)
		require.Empty(t, done)
		got := e.llm.Requests()
		require.Len(t, got, 1)
		require.Contains(t, got[0].UserTexts, "keep first")
		require.Contains(t, got[0].UserTexts, "keep second")
		require.NotContains(t, got[0].UserTexts, "forget this")
		require.NotContains(t, string(crossRead(t, path)), "clear_pending")
	})
}

// Both replay paths must stop before sending an unsaved clear and
// apply its marker once the compaction log is writable again.
func TestCheckpointFailedClear(t *testing.T) {
	t.Parallel()

	ok := fakellm.Reply{Text: "done"}
	e := newEnv(t, ok, fakellm.Reply{Text: "SUMMARY"}, ok)
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "obsolete docs rule")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "prior docs/task.go")
	require.NoError(t, s.Compact())
	send(t, s, ev, "after summary")
	id := s.ID()
	require.NoError(t, s.Close())
	path := filepath.Join(e.StateDir, "sessions", id+".compaction.jsonl")
	compareCheckpoint(t, e, id, 2, func(_ bool) {
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		e.llm.Script(waitingTool(gate), ok)
		settings := e.settings().WithMode(approval.ModeWorkspace)
		s, ev := preparedSession(t, preparedConfig(e), settings, id)
		_, err := s.Submit("before clear")
		require.NoError(t, err)
		waitSeen(t, e.llm, 1)
		require.NoError(t, os.Rename(path, path+".saved"))
		require.NoError(t, os.Mkdir(path, 0o700))
		journalLiveClear(t, s, ev)
		release()
		ev.finished()
		ev.idle()
		_, done := compactions(ev.all)
		require.Len(t, done, 1)
		require.Equal(t, compaction.TriggerClear, done[0].Trigger)
		require.NotEmpty(t, done[0].Err)
		require.Equal(t, 1, len(e.llm.Requests()))
		require.NoError(t, s.Close())
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.Rename(path+".saved", path))
		next, events := preparedSession(t, preparedConfig(e), settings, id)
		send(t, next, events, "retry")
		require.NoError(t, next.Close())
		got := e.llm.Requests()
		require.Len(t, got, 2)
		require.Equal(t, []string{"retry"}, got[1].UserTexts)
		require.NotContains(t, strings.Join(got[1].DeveloperTexts, "\n"), "obsolete docs rule")
	})
}

// A clear can be interrupted after writing its marker in the tail of
// an older checkpoint. A pathless retry must restore the task's rules.
func TestCheckpointInterruptedActiveClear(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"changed", "unreadable", "unchanged"} {
		t.Run(state, func(t *testing.T) {
			gate := make(chan struct{})
			defer close(gate)
			e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"}, fakellm.Reply{Text: "canceled", Gate: gate}, fakellm.Reply{Text: "later"})
			const task = "read api/task.go"
			const original = "API rule from pending task"
			ruleFile(t, e.Workspace, "api/AGENTS.md", original)
			ruleFile(t, e.Workspace, "docs/AGENTS.md", "retired docs rule")
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "prior docs/task.go")
			require.NoError(t, s.Compact())
			send(t, s, ev, "after summary")
			id := s.ID()
			path := filepath.Join(e.StateDir, "sessions", id)
			checkpoint := crossRead(t, path+".checkpoint.json")
			summaries := crossRead(t, path+".compaction.jsonl")
			_, err := s.Submit(task)
			require.NoError(t, err)
			waitSeen(t, e.llm, 4)
			require.NoError(t, s.Clear())
			_, err = s.SteerNow("later steer")
			require.NoError(t, err)
			ev.finished()
			ev.idle()
			require.NoError(t, s.Close())

			raw := crossRead(t, path+".session.jsonl")
			at := bytes.Index(raw, []byte("uah-context-v1:clear-live-active-"))
			require.Positive(t, at)
			cut := at + bytes.IndexByte(raw[at:], '\n') + 1
			require.Greater(t, cut, at)
			require.NotContains(t, string(raw[:cut]), "later steer")
			require.NoError(t, os.Truncate(path+".session.jsonl", int64(cut)))
			require.NoError(t, os.WriteFile(path+".compaction.jsonl", summaries, 0o600))
			require.NoError(t, os.WriteFile(path+".checkpoint.json", checkpoint, 0o600))
			want := original
			switch state {
			case "changed":
				want = "updated API rule"
				ruleFile(t, e.Workspace, "api/AGENTS.md", want)
			case "unreadable":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "\xff")
			}
			compareCheckpoint(t, e, id, 2, func(hit bool) {
				for i, prompt := range []string{"resume", "again"} {
					if i > 0 {
						crossCheckpoint(t, e, id, hit)
					}
					e.llm.Script(fakellm.Reply{Text: "done"})
					next, events := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
					send(t, next, events, prompt)
					require.NoError(t, next.Close())
					req := e.llm.Requests()
					require.Len(t, req, i+1)
					require.Equal(t, []string{task, "resume", "again"}[:i+2], req[i].UserTexts)
					notes := strings.Join(req[i].DeveloperTexts, "\n")
					require.NotContains(t, notes, "retired docs rule")
					require.Equal(t, 1, strings.Count(notes, want), "expected pending task instructions on run %d", i+1)
				}
			})
		})
	}
}

// A task in the tail may still be unanswered when the next run opens.
// A permission change inserts a developer note between the two tasks.
// Clear during the blocked summary and compare the complete requests.
func TestCheckpointUnansweredBeforeClear(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	defer close(gate)
	e := newEnv(t, fakellm.Reply{Text: "before"}, fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "canceled", Gate: gate})
	const task = "read api/open.go"
	const policy = "rule for the interrupted task"
	ruleFile(t, e.Workspace, "api/AGENTS.md", policy)
	ruleFile(t, e.Workspace, "docs/AGENTS.md", "obsolete policy")
	s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
	send(t, s, ev, "prior docs/task.go")
	require.NoError(t, s.Compact())
	_, err := s.Submit(task)
	require.NoError(t, err)
	waitSeen(t, e.llm, 3)
	id := s.ID()
	require.NoError(t, s.Close())
	compareCheckpoint(t, e, id, 1, func(_ bool) {
		entered, release := make(chan struct{}), make(chan struct{})
		finish := sync.OnceFunc(func() { close(release) })
		defer finish()
		cfg := preparedConfig(e)
		cfg.BeforeCompact = func(ctx context.Context, _ string, _ compaction.Trigger) error {
			close(entered)
			select {
			case <-release:
				return errors.New("stop summary")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		e.llm.Script(fakellm.Reply{Text: "done"})
		next, events := preparedSession(t, cfg, e.settings().WithMode(approval.ModeReadOnly), id)
		require.NoError(t, next.Compact())
		_, err := next.Submit("resume")
		require.NoError(t, err)
		events.until("manual compaction", isA[engine.CompactionStarted])
		<-entered
		journalLiveClear(t, next, events)
		finish()
		require.Equal(t, "done", events.finished().Answer)
		events.idle()
		require.NoError(t, next.Close())
		reqs := e.llm.Requests()
		require.Len(t, reqs, 1)
		require.Equal(t, []string{task, "resume"}, reqs[0].UserTexts)
		notes := strings.Join(reqs[0].DeveloperTexts, "\n")
		require.NotContains(t, notes, "obsolete policy")
		require.Equal(t, 1, strings.Count(notes, policy))
	})
}
