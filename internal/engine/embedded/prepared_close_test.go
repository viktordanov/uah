package embedded_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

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
	t.Parallel()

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
			open := clearSession(t, e, cfg)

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

func clearSession(t *testing.T, e *env, cfg embedded.Config) func(string) (*session.Session, *events) {
	t.Helper()

	return func(id string) (*session.Session, *events) {
		t.Helper()
		s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
			ID: id, Resumed: id != "", Source: session.SourceTUI, SessionsDir: filepath.Join(e.StateDir, "sessions"),
			Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })

		return s, &events{t: t, s: s}
	}
}

func journalLiveClear(t *testing.T, s *session.Session, ev *events) string {
	t.Helper()
	require.NoError(t, s.Clear())
	var marker string
	ev.until("journaled replacement baseline", func(e core.Event) bool {
		m, ok := e.(core.DeveloperMessage)
		if ok && strings.HasPrefix(m.ID, "uah-context-v1:clear-") {
			marker = m.ID
			return true
		}

		return false
	})

	return marker
}

// Reproduce a store written before clear IDs and explicit idle markers.
func legacyClear(t *testing.T, pending, journal []byte) ([]byte, []byte) {
	t.Helper()
	var sc session.Sidecar
	require.NoError(t, json.Unmarshal(pending, &sc))
	require.NotEmpty(t, sc.ClearID)
	tag := []byte(".request-" + sc.ClearID)
	require.Contains(t, string(journal), string(tag))
	journal = bytes.ReplaceAll(journal, tag, nil)
	journal = bytes.ReplaceAll(journal, []byte("uah-context-v1:clear-idle-"), []byte("uah-context-v1:clear-"))
	sc.ClearID = ""
	pending, err := json.Marshal(sc)
	require.NoError(t, err)

	return pending, journal
}

// A clear can be both pending in the sidecar and already journaled.
// Its interrupted turn still needs an answer. A new idle clear, even
// one closed before the next run, supersedes that boundary.
func TestPreparedContextCloseAfterClearMarker(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"alone", "queued steer", "prior clear", "twice", "legacy", "fresh clear", "fresh clear reopened"} {
		t.Run(action, func(t *testing.T) {
			response := make(chan struct{})
			defer close(response)
			ok := fakellm.Reply{Text: "done"}
			e := newEnv(t, ok, fakellm.Reply{Text: "interrupted", Gate: response}, ok, ok)
			ruleFile(t, e.Workspace, "old/AGENTS.md", "obsolete scope")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "unanswered scope")
			ruleFile(t, e.Workspace, "fresh/AGENTS.md", "queued scope")
			cfg, arm, wait, resume := gatedProbe(t, e)
			defer resume()
			dir := filepath.Join(e.StateDir, "sessions")
			open := clearSession(t, e, cfg)
			s, ev := open("")
			id := s.ID()
			if action == "prior clear" {
				require.NoError(t, s.Clear())
			}
			send(t, s, ev, "read old/main.go")
			const task = "read api/item.go"
			_, err := s.Submit(task)
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			ev.until("active turn", isA[core.TurnStarted])
			marker := journalLiveClear(t, s, ev)
			if action == "twice" {
				next := journalLiveClear(t, s, ev)
				require.NotEqual(t, marker, next)
				marker = next
			}
			var queued []string
			if action == "queued steer" {
				queued = []string{"read fresh/main.go"}
				arm()
				_, err = s.SteerNow(queued[0])
				require.NoError(t, err)
				wait()
			}
			closed := make(chan error, 1)
			go func() { closed <- s.Close() }()
			require.Equal(t, core.StatusInterrupted, ev.finished().Status)
			resume()
			require.NoError(t, <-closed)
			sc, found, err := session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			require.True(t, sc.ClearPending)
			require.NotEmpty(t, sc.ClearID)
			require.Contains(t, marker, sc.ClearID)
			require.Equal(t, queued, sc.Queued)
			if action == "legacy" {
				base := filepath.Join(dir, id)
				pending, err := os.ReadFile(base + ".uah.json")
				require.NoError(t, err)
				journal, err := os.ReadFile(base + ".session.jsonl")
				require.NoError(t, err)
				pending, journal = legacyClear(t, pending, journal)
				require.NoError(t, os.WriteFile(base+".uah.json", pending, 0o600))
				require.NoError(t, os.WriteFile(base+".session.jsonl", journal, 0o600))
			}

			s, ev = open(id)
			want := slices.Concat([]string{task}, queued, []string{"resume"})
			fresh := strings.HasPrefix(action, "fresh clear")
			if fresh {
				require.NoError(t, s.Clear())
				want = []string{"resume"}
				if action == "fresh clear reopened" {
					require.NoError(t, s.Close())
					s, ev = open(id)
				}
			}
			send(t, s, ev, "resume")
			require.NoError(t, s.Close())
			_, done := compactions(ev.all)
			require.Len(t, done, 1)
			require.Equal(t, compaction.TriggerClear, done[0].Trigger)
			require.Empty(t, done[0].Err)
			sc, found, err = session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			assert.False(t, sc.ClearPending)
			assert.Empty(t, sc.ClearID)
			assert.Empty(t, sc.Queued)

			s, ev = open(id)
			send(t, s, ev, "again")
			started, done := compactions(ev.all)
			assert.Empty(t, started)
			assert.Empty(t, done)
			req := e.llm.Requests()
			require.Len(t, req, 4)
			assert.Equal(t, want, req[2].UserTexts)
			assert.Equal(t, append(want, "again"), req[3].UserTexts)
			for _, r := range req[2:] {
				notes := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete scope")
				if fresh {
					assert.NotContains(t, notes, "unanswered scope")
				} else {
					assert.Equal(t, 1, strings.Count(notes, "unanswered scope"))
				}
				assert.Equal(t, len(queued), strings.Count(notes, "queued scope"))
			}
		})
	}
}

// Interrupt a fresh idle clear after its new task was journaled. Whether
// the session has observed CompactionStarted or not, that task survives
// while an unanswered task from before the idle clear stays discarded.
func TestPreparedContextInterruptedIdleClear(t *testing.T) {
	t.Parallel()

	for _, stage := range []string{"before start", "after start", "legacy", "committed", "superseded live clear", "superseded live clear after start"} {
		t.Run(stage, func(t *testing.T) {
			response := make(chan struct{})
			defer close(response)
			ok := fakellm.Reply{Text: "done"}
			e := newEnv(t, fakellm.Reply{Text: "aborted", Gate: response}, fakellm.Reply{Text: "lost reply"}, ok, ok)
			ruleFile(t, e.Workspace, "old/AGENTS.md", "obsolete scope")
			ruleFile(t, e.Workspace, "fresh/AGENTS.md", "current scope")
			open := clearSession(t, e, preparedConfig(e))
			s, ev := open("")
			id := s.ID()
			_, err := s.Submit("read old/item.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ev.until("active turn", isA[core.TurnStarted])
			if strings.HasPrefix(stage, "superseded") {
				journalLiveClear(t, s, ev)
			}
			require.NoError(t, s.Close())

			s, _ = open(id)
			require.NoError(t, s.Clear())
			require.NoError(t, s.Close())
			base := filepath.Join(e.StateDir, "sessions", id)
			pending, err := os.ReadFile(base + ".uah.json")
			require.NoError(t, err)
			require.Contains(t, string(pending), "clear_pending")
			s, ev = open(id)
			const fresh = "read fresh/item.go"
			send(t, s, ev, fresh)
			require.NoError(t, s.Close())
			require.Equal(t, []string{fresh}, e.llm.Requests()[1].UserTexts)

			journal, err := os.ReadFile(base + ".session.jsonl")
			require.NoError(t, err)
			end := bytes.Index(journal, []byte("lost reply"))
			require.Positive(t, end)
			journal = journal[:bytes.LastIndexByte(journal[:end], '\n')+1]
			require.Contains(t, string(journal), fresh)
			require.Contains(t, string(journal), "uah-context-v1:clear-")
			if stage == "legacy" {
				pending, journal = legacyClear(t, pending, journal)
			}
			require.NoError(t, os.WriteFile(base+".session.jsonl", journal, 0o600))
			if stage != "committed" {
				require.NoError(t, os.WriteFile(base+".compaction.jsonl", nil, 0o600))
			}
			if !strings.HasSuffix(stage, "after start") {
				require.NoError(t, os.WriteFile(base+".uah.json", pending, 0o600))
			}
			for i, prompt := range []string{"resume", "again"} {
				s, ev = open(id)
				send(t, s, ev, prompt)
				require.NoError(t, s.Close())
				_, done := compactions(ev.all)
				if stage == "committed" {
					assert.Empty(t, done, "the matching clear is already durable")
				} else {
					assert.Len(t, done, 1-i)
				}
				sc, found, err := session.ReadSidecar(filepath.Dir(base), id)
				require.NoError(t, err)
				require.True(t, found)
				assert.False(t, sc.ClearPending)
				assert.Empty(t, sc.ClearID)
				req := e.llm.Requests()[2+i]
				assert.Equal(t, []string{fresh, "resume", "again"}[:2+i], req.UserTexts)
				notes := strings.Join(req.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete scope")
				assert.Equal(t, 1, strings.Count(notes, "current scope"))
			}
		})
	}
}

// A failed append cannot release a request containing pre-clear messages.
// The next run must still apply the clear, including after a reopen.
func TestPreparedContextClearSaveFailure(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"live", "reopen", "preparation disabled"} {
		t.Run(kind, func(t *testing.T) {
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, waitingTool(gate), ok, ok, ok)
			cfg := preparedConfig(e)
			cfg.ContextPreparation = kind != "preparation disabled"
			ruleFile(t, e.Workspace, "old/AGENTS.md", "obsolete scope")
			open := clearSession(t, e, cfg)
			s, ev := open("")
			id := s.ID()
			send(t, s, ev, "read old/item.go")
			_, err := s.Submit("before clear")
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			dir := filepath.Join(e.StateDir, "sessions")
			log := compaction.OpenLog(dir, id)
			require.NoError(t, os.Mkdir(log.Path(), 0o700))
			if cfg.ContextPreparation {
				journalLiveClear(t, s, ev)
			} else {
				require.NoError(t, s.Clear())
			}
			release()
			result := ev.finished()
			ev.idle()
			_, done := compactions(ev.all)
			require.Len(t, done, 1)
			require.Equal(t, compaction.TriggerClear, done[0].Trigger)
			require.NotEmpty(t, done[0].Err)
			assert.NotEqual(t, core.StatusOK, result.Status)
			assert.Equal(t, 2, len(e.llm.Requests()), "no provider request after a failed clear")
			if kind != "live" {
				require.NoError(t, s.Close())
			}
			sc, found, err := session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			assert.True(t, sc.ClearPending)
			require.NotEmpty(t, sc.ClearID)
			request := sc.ClearID
			require.NoError(t, os.Remove(log.Path()))
			if kind != "live" {
				s, ev = open(id)
			}
			send(t, s, ev, "after retry")
			require.NoError(t, s.Close())
			sc, found, err = session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			assert.False(t, sc.ClearPending)
			assert.Empty(t, sc.ClearID)
			s, ev = open(id)
			send(t, s, ev, "next")
			requests := e.llm.Requests()
			require.Len(t, requests, 4)
			for i, r := range requests[2:] {
				assert.Equal(t, []string{"after retry", "next"}[:i+1], r.UserTexts)
				assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "obsolete scope")
			}
			records, corrupt, err := log.Records()
			require.NoError(t, err)
			require.Zero(t, corrupt)
			require.Len(t, records, 1)
			require.Equal(t, compaction.TriggerClear, records[0].Trigger)
			assert.Equal(t, request, records[0].ClearID)
		})
	}
}

func TestPreparedContextClearBeforeFirstSubmit(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "first"}, fakellm.Reply{Text: "second"})
	cfg := preparedConfig(e)
	cfg.ContextPreparation = false
	open := clearSession(t, e, cfg)
	s, ev := open("")
	id := s.ID()
	require.NoError(t, s.Clear())
	send(t, s, ev, "first task")
	require.NoError(t, s.Close())
	_, done := compactions(ev.all)
	require.Len(t, done, 1)
	require.Empty(t, done[0].Err)
	s, ev = open(id)
	send(t, s, ev, "second task")
	_, done = compactions(ev.all)
	require.Empty(t, done)
	require.Equal(t, []string{"first task", "second task"}, e.llm.Requests()[1].UserTexts)
}

// Crash after the compaction log is synced but before the sidecar is
// updated. The next open must preserve every task since the clear, even
// when the caller has changed its preparation setting in the meantime.
func TestClearLostAcknowledgement(t *testing.T) {
	t.Parallel()

	for _, stage := range []string{"idle", "before first task", "enable preparation", "new request"} {
		t.Run(stage, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, ok, ok)
			cfg := preparedConfig(e)
			cfg.ContextPreparation = false
			open := clearSession(t, e, cfg)
			s, ev := open("")
			id := s.ID()
			if stage != "before first task" {
				send(t, s, ev, "forget this")
			}
			require.NoError(t, s.Clear())
			require.NoError(t, s.Close())
			dir := filepath.Join(e.StateDir, "sessions")
			path := filepath.Join(dir, id+".uah.json")
			pending, err := os.ReadFile(path)
			require.NoError(t, err)
			var sc session.Sidecar
			require.NoError(t, json.Unmarshal(pending, &sc))
			require.True(t, sc.ClearPending)
			require.NotEmpty(t, sc.ClearID)

			s, ev = open(id)
			send(t, s, ev, "keep first")
			send(t, s, ev, "keep second")
			require.NoError(t, s.Close())
			want := []string{"keep first", "keep second", "resume"}
			prior := e.llm.Requests()
			require.Equal(t, want[:2], prior[len(prior)-1].UserTexts)
			if stage == "new request" {
				sc.ClearID = "different"
				pending, err = json.Marshal(sc)
				require.NoError(t, err)
				want = want[2:]
			}
			require.NoError(t, os.WriteFile(path, pending, 0o600))
			cfg.ContextPreparation = stage == "enable preparation"
			s, ev = clearSession(t, e, cfg)(id)
			send(t, s, ev, "resume")
			require.NoError(t, s.Close())
			reqs := e.llm.Requests()
			assert.Equal(t, want, reqs[len(reqs)-1].UserTexts)
			_, done := compactions(ev.all)
			if stage == "new request" {
				require.Len(t, done, 1)
				assert.Equal(t, sc.ClearID, done[0].ClearID)
			} else {
				assert.Empty(t, done)
			}
			after, found, err := session.ReadSidecar(dir, id)
			require.NoError(t, err)
			require.True(t, found)
			assert.False(t, after.ClearPending)
			assert.Empty(t, after.ClearID)
		})
	}
}

// An idle clear discards the previous run's unanswered tasks. The
// next task remains pending even if the clear itself needs recovery.
func TestIdleClearInterruptedTaskWithoutPreparation(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"first task", "prior answer", "retry", "retry with preparation"} {
		t.Run(kind, func(t *testing.T) {
			gate := make(chan struct{})
			defer close(gate)
			ok := fakellm.Reply{Text: "done"}
			replies := []fakellm.Reply{{Text: "canceled", Gate: gate}, {Text: "lost reply"}, ok}
			prior := 0
			if kind == "prior answer" {
				replies = append([]fakellm.Reply{ok}, replies...)
				prior++
			}
			e := newEnv(t, replies...)
			cfg := preparedConfig(e)
			cfg.ContextPreparation = false
			open := clearSession(t, e, cfg)
			s, ev := open("")
			id := s.ID()
			if prior != 0 {
				send(t, s, ev, "prior answer")
			}
			_, err := s.Submit("interrupted task")
			require.NoError(t, err)
			waitSeen(t, e.llm, prior+1)
			ev.until("active turn", isA[core.TurnStarted])
			require.NoError(t, s.Close())
			s, _ = open(id)
			require.NoError(t, s.Clear())
			require.NoError(t, s.Close())

			dir := filepath.Join(e.StateDir, "sessions")
			base := filepath.Join(dir, id)
			log := compaction.OpenLog(dir, id)
			pending, err := os.ReadFile(base + ".uah.json")
			require.NoError(t, err)
			s, ev = open(id)
			send(t, s, ev, "new task")
			require.NoError(t, s.Close())
			reqs := e.llm.Requests()
			require.Len(t, reqs, prior+2)
			assert.Equal(t, []string{"new task"}, reqs[prior+1].UserTexts)
			assert.Empty(t, reqs[prior+1].DeveloperTexts)
			if strings.HasPrefix(kind, "retry") {
				// Stop the journal after the new input, before the
				// response or the compaction has become durable.
				journal, err := os.ReadFile(base + ".session.jsonl")
				require.NoError(t, err)
				end := bytes.Index(journal, []byte("lost reply"))
				require.Positive(t, end)
				journal = journal[:bytes.LastIndexByte(journal[:end], '\n')+1]
				require.Contains(t, string(journal), "new task")
				require.NoError(t, os.WriteFile(base+".session.jsonl", journal, 0o600))
				require.NoError(t, os.WriteFile(log.Path(), nil, 0o600))
				require.NoError(t, os.WriteFile(base+".uah.json", pending, 0o600))
				cfg.ContextPreparation = kind == "retry with preparation"
			}
			s, ev = clearSession(t, e, cfg)(id)
			send(t, s, ev, "resume")
			require.NoError(t, s.Close())
			req := e.llm.Requests()
			last := req[len(req)-1]
			assert.Equal(t, []string{"new task", "resume"}, last.UserTexts)
			if cfg.ContextPreparation {
				require.NotEmpty(t, last.DeveloperTexts)
			} else {
				assert.Empty(t, last.DeveloperTexts)
			}
			records, bad, err := log.Records()
			require.NoError(t, err)
			require.Zero(t, bad)
			require.Len(t, records, 1)
			assert.Positive(t, records[0].Covered)
		})
	}
}
