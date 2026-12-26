package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A compacted continuation retains the objective's path even when
// the shorter goal-change record had to omit it. Status and wrapper
// words cannot acquire instructions when a session reopens.
func TestCheckpointGoalPaths(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"enabled", "omitted record", "disabled", "instructions off", "cleared"} {
		t.Run(kind, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, ok, fakellm.Reply{Text: "SUMMARY"}, ok)
			cfg := preparedConfig(e)
			cfg.ContextPreparation = kind != "disabled"
			cfg.InstructionsOff = kind == "instructions off"
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
				Interactive: true, Settings: settings, Goals: goal.Settings{TurnsPerRun: 2, MaxContinuations: 2},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			objective := "inspect a&b/main.go"
			if kind == "omitted record" {
				objective = strings.Repeat("x", 900) + " " + objective
			}
			_, err = s.SetGoal(objective)
			require.NoError(t, err)
			ev.idle()
			require.Len(t, e.llm.Requests(), 2)
			if kind == "cleared" {
				require.NoError(t, s.Clear())
			} else {
				require.NoError(t, s.Compact())
			}
			send(t, s, ev, "next")
			id := s.ID()
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "a&b/AGENTS.md", "GOAL OBJECTIVE RULE")
			for _, name := range []string{"goal", "user_goal", "complete", "blocked", "a&amp;b"} {
				ruleFile(t, e.Workspace, name+"/AGENTS.md", "UNRELATED TEMPLATE RULE")
			}
			compareCheckpoint(t, e, id, 2, func(_ bool) {
				e.llm.Script(ok, ok)
				for range 2 {
					next, events := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
					send(t, next, events, "continue")
					require.NoError(t, next.Close())
				}
				req := e.llm.Requests()
				require.Len(t, req, 2)
				for _, r := range req {
					text := strings.Join(r.DeveloperTexts, "\n")
					require.NotContains(t, text, "UNRELATED TEMPLATE RULE")
					require.Equal(t, kind == "enabled" || kind == "omitted record", strings.Contains(text, "GOAL OBJECTIVE RULE"))
				}
				require.Equal(t, req[0].DeveloperTexts, req[1].DeveloperTexts)
			})
		})
	}
}

// Keep the goal skill that follows the summary even if the earlier
// copy was compacted. The new user message has no skill mention.
func TestCheckpointGoalSkillAfterSummary(t *testing.T) {
	t.Parallel()

	ok := fakellm.Reply{Text: "ok"}
	e := newEnv(t, fakellm.Reply{Text: "first", InputTokens: 250_000}, fakellm.Reply{Text: "SUMMARY"}, ok)
	const body = "Instructions to keep after the summary"
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "triage", body)
	cfg := preparedConfig(e)
	cfg.Compaction.Percent = 90
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
		Interactive: true, Settings: settings, Goals: goal.Settings{TurnsPerRun: 3, MaxContinuations: 2},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	_, err = s.SetGoal("use $triage")
	require.NoError(t, err)
	ev.idle()
	reqs := e.llm.Requests()
	require.Len(t, reqs, 3)
	require.Equal(t, 1, strings.Count(strings.Join(reqs[2].DeveloperTexts, "\n"), body))
	id := s.ID()
	require.NoError(t, s.Close())
	compareCheckpoint(t, e, id, 1, func(_ bool) {
		e.llm.Script(ok)
		next, events := preparedSession(t, preparedConfig(e), e.settings().WithMode(approval.ModeWorkspace), id)
		send(t, next, events, "continue")
		require.NoError(t, next.Close())
		requests := e.llm.Requests()
		require.Len(t, requests, 1)
		require.Contains(t, strings.Join(requests[0].UserTexts, "\n"), "SUMMARY")
		require.Equal(t, 1, strings.Count(strings.Join(requests[0].DeveloperTexts, "\n"), body))
	})
}

func TestCheckpointOmittedWorkspace(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"unchanged", "updated", "alias", "over-budget alias", "clear"} {
		t.Run(kind, func(t *testing.T) {
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, ok, fakellm.Reply{Text: "SUMMARY"}, ok)
			path := omittedProject(t, e, kind == "alias" || kind == "over-budget alias")
			if kind == "over-budget alias" {
				ruleFile(t, e.Workspace, "large.md", strings.Repeat("x", instructions.MaxIncludeBytes))
				ruleFile(t, e.Workspace, "AGENTS.md", "@one/guide.md\n@large.md\n@two/guide.md")
			}
			open := func(id string) (*session.Session, *events) {
				t.Helper()
				cfg, settings := projectSetup(t, e)
				return preparedSession(t, cfg, settings, id)
			}
			s, ev := open("")
			send(t, s, ev, "start")
			require.NoError(t, s.Compact())
			send(t, s, ev, "after")
			id := s.ID()
			require.NoError(t, s.Close())
			before := e.llm.Requests()
			prior := workspaceUpdates(before[len(before)-1].DeveloperTexts)
			if kind != "unchanged" {
				require.NoError(t, os.WriteFile(path, []byte("HIDDEN REPLACEMENT"), 0o600))
			}
			compareCheckpoint(t, e, id, 1, func(_ bool) {
				next, events := open(id)
				if kind == "clear" {
					require.NoError(t, next.Clear())
				}
				send(t, next, events, "reopen")
				require.NoError(t, next.Close())
				req := e.llm.Requests()
				require.Len(t, req, 1)
				updates := workspaceUpdates(req[0].DeveloperTexts)
				if kind == "unchanged" {
					require.Empty(t, updates)
				} else {
					// When an earlier include spends part of the budget,
					// the initial truncation can already have a correction.
					require.Len(t, updates, len(prior)+1)
					if len(prior) != 0 {
						require.Equal(t, prior, updates[:len(prior)])
						require.NotEqual(t, prior[len(prior)-1], updates[len(prior)])
					}
					updates = updates[len(prior):]
					require.Contains(t, updates[0], "Project source version")
					// The second link has its own local policy unless the
					// include budget is exhausted before reaching it.
					require.Equal(t, kind == "alias", strings.Contains(updates[0], "HIDDEN REPLACEMENT"))
					require.Equal(t, kind == "alias", strings.Contains(req[0].System, "HIDDEN REPLACEMENT"))
				}
			})
		})
	}
}
