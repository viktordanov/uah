package embedded_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func crossRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotEmpty(t, data)

	return data
}

func crossCheckpoint(t *testing.T, e *env, id string, hit bool) {
	t.Helper()
	path := filepath.Join(e.StateDir, "sessions", id+".checkpoint.json")
	crossRead(t, path)
	if !hit {
		require.NoError(t, os.Remove(path))
	}
}

// Exercise the same session twice, with the original checkpoint first.
// Restore the authoritative bytes only after the first session closes.
// Fresh fake providers restart the response IDs for exact wire comparisons.
func compareCheckpoint(t *testing.T, e *env, id string, runs int, exercise func(bool)) {
	t.Helper()
	dir := filepath.Join(e.StateDir, "sessions")
	log, side := filepath.Join(dir, id+".session.jsonl"), filepath.Join(dir, id+".compaction.jsonl")
	history, summaries := crossRead(t, log), crossRead(t, side)
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	var want []fakellm.Request
	var records []compaction.Record
	for _, hit := range []bool{true, false} {
		if !hit {
			require.NoError(t, os.WriteFile(log, history, 0o600))
			require.NoError(t, os.WriteFile(side, summaries, 0o600))
		}
		crossCheckpoint(t, e, id, hit)
		e.llm = fakellm.New(t)
		start := len(hits())
		exercise(hit)
		launches := hits()[start:]
		require.Len(t, launches, runs)
		for i, restored := range launches {
			require.Equal(t, hit, restored, "launch %d", i+1)
		}

		got, bad, err := compaction.OpenLog(dir, id).Records()
		require.NoError(t, err)
		require.Zero(t, bad)
		require.NotEmpty(t, got)
		if hit {
			want, records = e.llm.Requests(), got
			continue
		}
		requests := e.llm.Requests()
		require.Len(t, requests, len(want))
		for i, req := range want {
			require.Equal(t, req, requests[i], "provider request %d", i+1)
		}
		require.Len(t, got, len(records))
		for i, r := range records {
			// Fresh turns have their own IDs, anchors and timestamps.
			// A clear built with a fresh baseline needs no reset ID.
			require.Equal(t, r.Trigger, got[i].Trigger)
			require.Equal(t, r.Covered, got[i].Covered)
			require.Equal(t, r.Floor, got[i].Floor)
			require.Equal(t, r.ResetContext != "", got[i].ResetContext != "")
			require.Equal(t, r.ClearID != "", got[i].ClearID != "")
			require.Equal(t, r.ClearBaseline != "", got[i].ClearBaseline != "")
			require.Equal(t, r.Ledger, got[i].Ledger)
			if r.Trigger == compaction.TriggerClear {
				require.Equal(t, r.Covered, r.Floor)
			}
		}
	}
}

// Queue more than one discovery window as a single runner batch.
// A disabled input must neither supply paths nor evict enabled inputs.
func crossDisabledBatch(t *testing.T, e *env, s *session.Session, ev *events) {
	t.Helper()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	before := len(e.llm.Requests())
	e.llm.Script(fakellm.Reply{Text: "go", Gate: gate}, fakellm.Reply{Text: "queued"})
	_, err := s.Submit("pause here")
	require.NoError(t, err)
	waitSeen(t, e.llm, before+1)
	var batch []string
	for i := range 129 {
		text := fmt.Sprintf("inspect private/file-%d.go", i)
		_, err := s.Submit(text)
		require.NoError(t, err)
		batch = append(batch, text)
	}
	release()
	require.Equal(t, core.StatusOK, ev.finished().Status)
	require.Equal(t, core.StatusOK, ev.finished().Status)
	ev.idle()
	req := e.llm.Requests()
	require.Len(t, req, before+2)
	users := req[before+1].UserTexts
	require.GreaterOrEqual(t, len(users), len(batch))
	require.Equal(t, batch, users[len(users)-len(batch):])
}

// The last opening-settings control precedes the cursor. A steer in the
// same run arrives after it, with no second control to disable discovery.
func crossDisabledSteer(t *testing.T, e *env, s *session.Session, ev *events) {
	t.Helper()
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	before, start := len(e.llm.Requests()), len(ev.all)
	e.llm.Script(fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "superseded", Gate: gate}, fakellm.Reply{Text: "after"})
	require.NoError(t, s.Compact())
	_, err := s.Submit("next step")
	require.NoError(t, err)
	waitSeen(t, e.llm, before+2)
	crossCheckpoint(t, e, s.ID(), true)
	_, err = s.SteerNow("read late/from-steer.go")
	require.NoError(t, err)
	release()
	require.Equal(t, "after", ev.finished().Answer)
	ev.idle()
	require.Equal(t, 1, countKind[core.RunStarted](ev.all[start:]))
}

func TestCheckpointPreparedDiscovery(t *testing.T) {
	t.Parallel()

	for _, position := range []string{"covered", "tail"} {
		t.Run(position, func(t *testing.T) {
			e := newEnv(t)
			gitIn(t, e.Workspace, "init", "-q", "-b", "before")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "old API policy")
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "read prior/one.go and api/main.go")
			_, live := s.Inject("failure at notify/one.go")
			require.True(t, live)
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			if position == "tail" {
				e.llm.Script(fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
				require.NoError(t, s.Compact())
				send(t, s, ev, "next step")
			}
			id := s.ID()
			require.NoError(t, s.Close())
			cfg.ContextPreparation = false
			s, ev = preparedSession(t, cfg, settings, id)
			crossDisabledBatch(t, e, s, ev)
			if position == "covered" {
				crossDisabledSteer(t, e, s, ev)
			}
			require.NoError(t, s.Close())
			log := string(crossRead(t, filepath.Join(e.StateDir, "sessions", id+".session.jsonl")))
			markers := []string{"uah-discovery-on:", "uah-discovery-off:", session.InjectedIDPrefix}
			for _, marker := range markers {
				require.True(t, strings.Contains(log, marker), "missing durable marker %q", marker)
			}

			gitIn(t, e.Workspace, "branch", "-m", "after")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "current API policy")
			ruleFile(t, e.Workspace, "prior/AGENTS.md", "prior enabled path")
			ruleFile(t, e.Workspace, "private/AGENTS.md", "disabled path")
			ruleFile(t, e.Workspace, "notify/AGENTS.md", "notification path")
			ruleFile(t, e.Workspace, "late/AGENTS.md", "disabled steer path")
			compareCheckpoint(t, e, id, 3, func(_ bool) {
				s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
				send(t, s, ev, "continue")
				send(t, s, ev, "again")
				send(t, s, ev, "read private/file-0.go, notify/one.go and late/from-steer.go")
				require.NoError(t, s.Close())
				req := e.llm.Requests()
				require.Len(t, req, 3)
				require.Contains(t, req[0].UserTexts, summaryText("SUMMARY"))
				if position == "covered" {
					require.Contains(t, req[0].UserTexts, "read late/from-steer.go")
				}
				require.Equal(t, req[0].DeveloperTexts, req[1].DeveloperTexts)
				first := strings.Join(req[0].DeveloperTexts, "\n")
				require.Contains(t, first, "Git branch: before")
				require.Contains(t, first, "old API policy")
				for _, piece := range []string{"Git branch: after", "current API policy", "prior enabled path"} {
					require.Equal(t, 1, strings.Count(first, piece), piece)
				}
				require.Greater(t, strings.LastIndex(first, "Git branch: after"), strings.LastIndex(first, "Git branch: before"))
				require.Greater(t, strings.LastIndex(first, "current API policy"), strings.LastIndex(first, "old API policy"))
				for _, piece := range []string{"disabled path", "notification path", "disabled steer path"} {
					require.NotContains(t, first, piece)
					require.Equal(t, 1, strings.Count(strings.Join(req[2].DeveloperTexts, "\n"), piece))
				}
				for _, item := range req[2].Input {
					for _, marker := range markers {
						require.NotContains(t, string(item), marker)
					}
				}
			})
		})
	}
}

// The covered prefix has two versions of one scope. Its raw developer
// count differs from the projected count when the live clear is built.
func TestCheckpointPreparedLiveTransition(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"mode", "clear", "disabled-clear"} {
		t.Run(action, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "first"}, fakellm.Reply{Text: "second"},
				fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "after"})
			ruleFile(t, e.Workspace, "api/AGENTS.md", "obsolete scope")
			s, ev := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), "")
			send(t, s, ev, "read api/file.go")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "active scope")
			send(t, s, ev, "continue")
			require.NoError(t, s.Compact())
			send(t, s, ev, "next step")
			id := s.ID()
			require.NoError(t, s.Close())

			compareCheckpoint(t, e, id, 2, func(hit bool) {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "active scope")
				gate := make(chan struct{})
				release := sync.OnceFunc(func() { close(gate) })
				defer release()
				e.llm.Script(waitingTool(gate), fakellm.Reply{Text: "finished"}, fakellm.Reply{Text: "reopened"})
				cfg, arm, wait, resume := gatedProbe(t, e)
				defer resume()
				cfg.ContextPreparation = action != "disabled-clear"
				settings := e.settings().WithMode(approval.ModeWorkspace)
				s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{ID: id, Resumed: true, Interactive: true, Settings: settings})
				require.NoError(t, err)
				t.Cleanup(func() { _ = s.Close() })
				ev := &events{t: t, s: s}
				_, err = s.Submit("live task")
				require.NoError(t, err)
				waitSeen(t, e.llm, 1)
				ev.until("first turn", isA[core.TurnStarted])
				switch action {
				case "mode":
					settings = settings.WithMode(approval.ModeReadOnly)
					applied, err := s.SetSettings(settings)
					require.NoError(t, err)
					require.Equal(t, session.AppliedLive, applied)
				case "clear":
					// Force Build to finish before the baseline arrives.
					arm()
					require.NoError(t, s.Clear())
					wait()
					release()
					ev.until("tool-result turn", isA[core.TurnStarted])
					require.Len(t, e.llm.Requests(), 1)
					resume()
				case "disabled-clear":
					require.NoError(t, s.Clear())
				}
				release()
				require.Equal(t, core.StatusOK, ev.finished().Status)
				ev.idle()
				require.NoError(t, s.Close())
				if action != "mode" {
					_, done := compactions(ev.all)
					require.Len(t, done, 1)
					require.Equal(t, compaction.TriggerClear, done[0].Trigger)
					require.Empty(t, done[0].Err)
					// The clear publishes a replacement checkpoint. Force
					// the second reopen down the same path as the first.
					crossCheckpoint(t, e, id, hit)
					ruleFile(t, e.Workspace, "api/AGENTS.md", "stale path rediscovered")
				}
				s, ev = preparedSession(t, preparedConfig(e), settings, id)
				send(t, s, ev, "unrelated task")
				require.NoError(t, s.Close())
				req := e.llm.Requests()
				require.Len(t, req, 3)
				notes := func(i int) string { return strings.Join(req[i].DeveloperTexts, "\n") }
				require.Contains(t, req[0].UserTexts, summaryText("SUMMARY"))
				require.Contains(t, notes(0), "active scope")
				require.NotContains(t, notes(0), "obsolete scope")
				if action == "mode" {
					require.Len(t, req[1].ToolOutputs, 1)
					for _, i := range []int{1, 2} {
						require.Equal(t, 1, strings.Count(notes(i), "Current permission mode: read-only."))
						require.Equal(t, 1, strings.Count(notes(i), "active scope"))
					}
					return
				}
				for _, i := range []int{1, 2} {
					require.NotContains(t, req[i].UserTexts, "read api/file.go")
					require.NotContains(t, req[i].UserTexts, summaryText("SUMMARY"))
					require.Empty(t, req[i].ToolOutputs)
					require.NotContains(t, notes(i), "active scope")
					require.NotContains(t, notes(i), "obsolete scope")
					require.NotContains(t, notes(i), "stale path rediscovered")
					if i == 1 && action == "disabled-clear" {
						require.Empty(t, req[i].DeveloperTexts)
					} else {
						require.Len(t, req[i].DeveloperTexts, 1)
						require.True(t, contextprep.IsPrepared(req[i].DeveloperTexts[0]))
					}
				}
			})
		})
	}
}
