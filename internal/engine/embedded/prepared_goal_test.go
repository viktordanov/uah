package embedded_test

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A goal and a status change both use the user role. Only the objective
// can name a directory. Check both kinds of continuation and a new file
// after reopening, when discovery can only use the journal.
func TestPreparedContextGoalPaths(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		turns   int
		enabled bool
	}{{"new run", 1, true}, {"same run", 3, true}, {"disabled", 3, false}} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			e := newEnv(t, fakellm.Reply{Text: "first", Gate: gate}, fakellm.Reply{Text: "next"}, fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "same"})
			for _, name := range []string{"goal", "user_goal", "complete", "blocked", "active", "a&amp;b"} {
				ruleFile(t, e.Workspace, name+"/AGENTS.md", "UNRELATED TEMPLATE RULE "+name)
			}
			ruleFile(t, e.Workspace, "a&b/AGENTS.md", "RULE BEFORE NEXT TURN")
			cfg := preparedConfig(e)
			cfg.ContextPreparation = tc.enabled
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
				Interactive: true, Settings: settings,
				Goals: goal.Settings{TurnsPerRun: tc.turns, MaxContinuations: 2},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			const objective = "check a&b/main.go and later/main.go"
			_, err = s.SetGoal(objective)
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			ruleFile(t, e.Workspace, "a&b/AGENTS.md", "UPDATED BEFORE NEXT TURN")
			finish()
			ev.idle()
			g, ok := s.Goal()
			require.True(t, ok)
			require.Equal(t, 2, g.Continuations)
			require.Equal(t, goal.StatusBudgetLimited, g.Status)
			var users []core.UserMessage
			for _, event := range ev.all {
				if m, ok := event.(core.UserMessage); ok {
					users = append(users, m)
				}
			}
			require.Len(t, users, 3)
			require.Equal(t, goal.UserSet(objective, ""), users[0].Text)
			for i, m := range users[1:] {
				kind, _ := goal.Parse(m.Text)
				require.Equal(t, goal.KindContinuation, kind, "turn %d", i)
				require.Contains(t, m.Text, "a&amp;b/main.go")
			}
			id := s.ID()
			require.NoError(t, s.Close())
			ruleFile(t, e.Workspace, "later/AGENTS.md", "DISCOVERED ON RESTART")
			cfg.ContextPreparation = true
			resumed, events := preparedSession(t, cfg, settings, id)
			send(t, resumed, events, "resume")
			send(t, resumed, events, "again")
			req := e.llm.Requests()
			require.Len(t, req, 4)
			for i, r := range req {
				text := strings.Join(r.DeveloperTexts, "\n")
				assert.NotContains(t, text, "UNRELATED TEMPLATE RULE", "request %d", i)
				if !tc.enabled {
					assert.NotContains(t, text, "DISCOVERED ON RESTART")
					assert.NotContains(t, text, "UPDATED BEFORE NEXT TURN")
					continue
				}
				assert.Contains(t, text, "RULE BEFORE NEXT TURN")
				assert.Equal(t, i >= 1, strings.Contains(text, "UPDATED BEFORE NEXT TURN"), "request %d", i)
				assert.Equal(t, i >= 2, strings.Contains(text, "DISCOVERED ON RESTART"), "request %d", i)
			}
			assert.Equal(t, req[2].DeveloperTexts, req[3].DeveloperTexts)
		})
	}
}

// The new objective is supplied by the session, while its user_goal
// record waits for the next run. Do not rely on that record for paths.
func TestPreparedContextGoalEdit(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	e := newEnv(t, fakellm.Reply{Text: "before", Gate: gate}, fakellm.Reply{Text: "after"}, fakellm.Reply{Text: "after restart"})
	for _, dir := range []string{"goal", "user_goal", "active", "paused", "complete", "blocked"} {
		ruleFile(t, e.Workspace, dir+"/AGENTS.md", "UNRELATED TEMPLATE RULE "+dir)
	}
	ruleFile(t, e.Workspace, "changed/AGENTS.md", "EDITED OBJECTIVE RULE")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	opts := session.Options{
		Interactive: true, Settings: settings,
		Goals:       goal.Settings{TurnsPerRun: 3, MaxContinuations: 2},
		SessionsDir: filepath.Join(e.StateDir, "sessions"),
	}
	s, err := session.Open(t.Context(), embedded.New(cfg), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	_, err = s.SetGoal("work on this")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	_, err = s.EditGoal("update changed/main.go")
	require.NoError(t, err)
	finish()
	ev.idle()
	opts.ID, opts.Resumed = s.ID(), true
	require.NoError(t, s.Close())
	again, err := session.Open(t.Context(), embedded.New(cfg), opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = again.Close() })
	send(t, again, &events{t: t, s: again}, "next")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for i, r := range req {
		text := strings.Join(r.DeveloperTexts, "\n")
		require.NotContains(t, text, "UNRELATED TEMPLATE RULE")
		require.Equal(t, i > 0, strings.Contains(text, "EDITED OBJECTIVE RULE"), "request %d", i)
	}
	require.Contains(t, req[2].UserTexts, goal.UserSet("update changed/main.go", ""))
}

// A new goal turn can be preparing while the user interrupts the
// session or sends an ordinary steer. The session loop must stay live.
func TestPreparedContextGoalInterrupt(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"interrupt", "close", "pause", "edit", "steer", "clear"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, fakellm.Reply{Text: "first", Gate: gate}, ok, ok, ok)
			ruleFile(t, e.Workspace, "api/AGENTS.md", "OBJECTIVE TASK RULE")
			ruleFile(t, e.Workspace, "user/AGENTS.md", "STEER TASK RULE")
			ruleFile(t, e.Workspace, "complete/AGENTS.md", "UNRELATED TEMPLATE RULE")
			cfg, arm, wait, release := gatedProbe(t, e)
			defer release()
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
				Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace), Goals: goal.Settings{TurnsPerRun: 4, MaxContinuations: 2},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			_, err = s.SetGoal("read api/goal.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			arm()
			finish()
			wait()
			require.Len(t, e.llm.Requests(), 1)
			switch action {
			case "interrupt":
				// Release on a regression before the harness escalates to
				// killing or abandoning the run.
				guard := time.AfterFunc(5*time.Second, release)
				defer guard.Stop()
				require.NoError(t, s.Interrupt())
				require.Equal(t, core.StatusInterrupted, ev.finished().Status, "stop before releasing the probe")
				require.True(t, guard.Stop(), "interrupt waited on goal preparation")
			case "close":
				closed := make(chan error, 1)
				go func() { closed <- s.Close() }()
				select {
				case err := <-closed:
					require.NoError(t, err)
				case <-time.After(5 * time.Second):
					t.Fatal("close waited on goal preparation")
				}
				require.Len(t, e.llm.Requests(), 1)
				return
			case "pause":
				_, err = s.PauseGoal()
				require.NoError(t, err)
			case "edit":
				_, err = s.EditGoal("update user/current.go")
				require.NoError(t, err)
			case "steer", "clear":
				if action == "clear" {
					require.NoError(t, s.Clear())
				}
				in, err := s.SteerNow("read user/current.go")
				require.NoError(t, err)
				ev.until("steer sent", func(event core.Event) bool {
					sent, ok := event.(session.InputSent)
					return ok && slices.Contains(sent.IDs, in.ID)
				})
			}
			release()
			ev.idle()
			req := e.llm.Requests()
			if action == "interrupt" || action == "pause" {
				g, exists := s.Goal()
				require.True(t, exists)
				require.Equal(t, goal.StatusPaused, g.Status)
				require.Equal(t, 1, g.Continuations)
				require.Len(t, req, 1)
				return
			}
			if action == "edit" {
				require.Len(t, req, 2)
				require.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "STEER TASK RULE")
				users := req[1].UserTexts
				require.NotEmpty(t, users)
				require.Equal(t, "update user/current.go", goal.ContinuationObjective(users[len(users)-1]))
				g, exists := s.Goal()
				require.True(t, exists)
				require.Equal(t, 2, g.Continuations)
				return
			}
			if action == "steer" {
				require.Len(t, req, 3)
				require.Len(t, req[1].UserTexts, 3)
				require.Len(t, req[2].UserTexts, 4)
			} else {
				require.Len(t, req, 2)
			}
			require.Contains(t, req[1].UserTexts, "read user/current.go")
			text := strings.Join(req[1].DeveloperTexts, "\n")
			require.Contains(t, text, "STEER TASK RULE")
			require.NotContains(t, text, "UNRELATED TEMPLATE RULE")
			if action == "clear" {
				require.Equal(t, []string{"read user/current.go"}, req[1].UserTexts)
				_, exists := s.Goal()
				require.False(t, exists)
				require.NotContains(t, text, "OBJECTIVE TASK RULE")
				id := s.ID()
				require.NoError(t, s.Close())
				resumed, events := preparedSession(t, cfg, e.settings().WithMode(approval.ModeWorkspace), id)
				send(t, resumed, events, "follow up")
				text = strings.Join(e.llm.Requests()[2].DeveloperTexts, "\n")
				require.Contains(t, text, "STEER TASK RULE")
				require.NotContains(t, text, "OBJECTIVE TASK RULE")
			}
		})
	}
}

// Git and sandbox facts still change when directory instructions are off.
// Only switching off all context preparation suppresses those updates.
func TestPreparedContextGoalCheckout(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		prepare bool
	}{{"no instructions", true}, {"no preparation", false}} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			finish := sync.OnceFunc(func() { close(gate) })
			defer finish()
			ok := fakellm.Reply{Text: "ok"}
			e := newEnv(t, fakellm.Reply{Text: "first", Gate: gate}, ok, ok)
			gitIn(t, e.Workspace, "init", "-q", "-b", "start")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "IGNORED OBJECTIVE RULE")
			cfg := preparedConfig(e)
			cfg.InstructionsOff = true
			cfg.ContextPreparation = tc.prepare
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
				Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
				Goals: goal.Settings{TurnsPerRun: 4, MaxContinuations: 3},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			_, err = s.SetGoal("check api/a.go")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			gitIn(t, e.Workspace, "branch", "-m", "next")
			finish()
			ev.idle()
			requests := e.llm.Requests()
			require.Len(t, requests, 3)
			runs := 0
			for _, event := range ev.all {
				if _, ok := event.(core.RunFinished); ok {
					runs++
				}
			}
			require.Equal(t, 1, runs)
			for i, req := range requests {
				notes := strings.Join(req.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "IGNORED OBJECTIVE RULE")
				assert.Equal(t, tc.prepare, strings.Contains(notes, "Git branch: start"), "request %d", i)
				assert.Equal(t, tc.prepare && i > 0, strings.Contains(notes, "Git branch: next"), "request %d", i)
			}
			assert.Equal(t, requests[1].DeveloperTexts, requests[2].DeveloperTexts)
		})
	}
}

// A live goal edit can introduce a skill after the opening batch. The
// third request still needs the skill, but only one copy in the history.
func TestGoalContinuationSkillMentions(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"edited", "set during run", "without preparation", "mentions off", "already visible"} {
		t.Run(kind, func(t *testing.T) {
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			ok := fakellm.Reply{Text: "done"}
			e := newEnv(t, fakellm.Reply{Text: "first", Gate: gate}, ok, ok, ok)
			root := filepath.Join(e.Workspace, ".agents", "skills")
			writeSkill(t, root, "release", "Follow the release checklist")
			writeSkill(t, root, "triage", "Follow the triage checklist")
			cfg := preparedConfig(e)
			cfg.ContextPreparation = kind != "without preparation"
			cfg.NoSkillMentions = kind == "mentions off"
			opts := session.Options{
				Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
				Goals: goal.Settings{TurnsPerRun: 4, MaxContinuations: 3},
			}
			s, err := session.Open(t.Context(), embedded.New(cfg), opts)
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			const task = "do $triage and $release with $release"
			switch kind {
			case "already visible":
				_, err = s.SetGoal(task)
			case "set during run":
				_, err = s.Submit("start")
			default:
				_, err = s.SetGoal("do $triage")
			}
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			switch kind {
			case "set during run":
				_, err = s.SetGoal(task)
			case "already visible":
			default:
				_, err = s.EditGoal(task)
			}
			require.NoError(t, err)
			release()
			ev.idle()
			reqs := e.llm.Requests()
			if kind == "set during run" {
				require.Len(t, reqs, 4)
			} else {
				require.Len(t, reqs, 3)
			}
			for i, req := range reqs {
				for _, skill := range []string{"triage", "release"} {
					want := 1
					if cfg.NoSkillMentions || i == 0 && (kind == "set during run" || skill == "release" && kind != "already visible") {
						want = 0
					}
					assert.Equal(t, want, strings.Count(strings.Join(req.DeveloperTexts, "\n"), "<name>"+skill+"</name>"), "%s on turn %d", skill, i)
				}
			}
		})
	}
}

// The previous request contains the skill. A summary before the next
// goal turn removes it from the covered history, so the pending version
// must remain available until the request is projected.
func TestGoalSkillAfterSummary(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{"manual", "automatic"} {
		t.Run(kind, func(t *testing.T) {
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			e := newEnv(t, fakellm.Reply{Text: "first", InputTokens: 250_000, Gate: gate},
				fakellm.Reply{Text: "SUMMARY"}, fakellm.Reply{Text: "next"})
			writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "triage", "Current skill instructions")
			cfg := preparedConfig(e)
			if kind == "automatic" {
				cfg.Compaction.Percent = 90
			}
			s, err := session.Open(t.Context(), embedded.New(cfg), session.Options{
				Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
				Goals: goal.Settings{TurnsPerRun: 3, MaxContinuations: 2},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			ev := &events{t: t, s: s}
			_, err = s.SetGoal("use $triage")
			require.NoError(t, err)
			waitSeen(t, e.llm, 1)
			if kind == "manual" {
				require.NoError(t, s.Compact())
			}
			release()
			ev.idle()
			req := e.llm.Requests()
			require.Len(t, req, 3)
			_, done := compactions(ev.all)
			require.Len(t, done, 1)
			require.Empty(t, done[0].Err)
			require.Contains(t, strings.Join(req[2].UserTexts, "\n"), "SUMMARY")
			for _, i := range []int{0, 2} {
				require.Equal(t, 1, strings.Count(strings.Join(req[i].DeveloperTexts, "\n"), "Current skill instructions"), "request %d", i)
			}
		})
	}
}

func TestGoalSkillReversion(t *testing.T) {
	t.Parallel()

	one, two := make(chan struct{}), make(chan struct{})
	first, second := sync.OnceFunc(func() { close(one) }), sync.OnceFunc(func() { close(two) })
	defer first()
	defer second()
	ok := fakellm.Reply{Text: "done"}
	e := newEnv(t, fakellm.Reply{Text: "first", Gate: one}, fakellm.Reply{Text: "second", Gate: two}, ok)
	root := filepath.Join(e.Workspace, ".agents", "skills")
	writeSkill(t, root, "triage", "First version")
	s, err := session.Open(t.Context(), embedded.New(preparedConfig(e)), session.Options{
		Interactive: true, Settings: e.settings().WithMode(approval.ModeWorkspace),
		Goals: goal.Settings{TurnsPerRun: 4, MaxContinuations: 3},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	ev := &events{t: t, s: s}
	_, err = s.SetGoal("use $triage")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	writeSkill(t, root, "triage", "Second version")
	first()
	waitSeen(t, e.llm, 2)
	writeSkill(t, root, "triage", "First version")
	second()
	ev.idle()
	req := e.llm.Requests()
	require.Len(t, req, 3)
	for i, want := range [][]string{{"First"}, {"First", "Second"}, {"First", "Second", "First"}} {
		var got []string
		for _, body := range req[i].DeveloperTexts {
			if strings.Contains(body, "<name>triage</name>") {
				_, description, _ := strings.Cut(body, "description: ")
				name, _, _ := strings.Cut(description, " ")
				got = append(got, name)
			}
		}
		assert.Equal(t, want, got, "request %d", i)
	}
}
