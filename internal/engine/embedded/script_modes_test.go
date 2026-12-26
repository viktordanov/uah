package embedded_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/review"
	"github.com/viktordanov/uah/internal/rules"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func testAutoScript(t *testing.T, bin string) {
	t.Helper()
	requireScriptSandbox(t)
	const cmd = `./uah tool call computer_use '{"action":"inspect","app":"Notes"}'`
	const allow = `{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"The user asked for it."}`
	const deny = `{"risk_level":"high","user_authorization":"low","outcome":"deny","rationale":"not authorized"}`
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{desktopBash(cmd)}}, fakellm.Reply{Text: allow},
		fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch blocked")}}, fakellm.Reply{Text: deny}, fakellm.Reply{Text: "done"})
	require.NoError(t, os.Symlink(bin, filepath.Join(e.Workspace, "uah")))
	eng := bridgeEngine(t, e, func(c *embedded.Config) {
		c.MCP, c.ComputerUse = nil, true
		c.Approver = approval.New(approval.Config{Policy: approval.OnRequest, Rules: []rules.Rule{{Pattern: [][]string{{"touch"}}, Decision: rules.Allow}}})
	})
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeAuto), Interactive: true})
	require.NoError(t, err)
	defer s.Close()
	ev := &events{t: t, s: s}
	_, err = s.Submit("Look up my shopping list in Notes")
	require.NoError(t, err)
	app := awaitApp(t, ev)
	require.NoError(t, s.Resolve(app.ID, approval.ApproveAppSession))
	ev.finished()
	require.Equal(t, 1, countKind[session.ApprovalRequested](ev.all))
	require.Equal(t, 2, countKind[engine.AutoReviewed](ev.all))
	require.NoFileExists(t, filepath.Join(e.Workspace, "blocked"))
	reqs := e.llm.Requests()
	require.Len(t, reqs, 5)
	bash := toolDescription(t, reqs[0], "Bash")
	require.Contains(t, bash, "uah tool call computer_use")
	require.Contains(t, bash, "verify one item")
	require.Contains(t, bash, "Stop on errors")
	prompt := strings.Join(reqs[1].UserTexts, " ")
	for _, want := range []string{"shopping list", "Inspect Notes", "uah tool call computer_use", e.Workspace, "Bash with computer_use"} {
		require.Contains(t, prompt, want)
	}
	require.Contains(t, reqs[1].System, "with read_file in this review")
	require.Contains(t, reqs[1].System, "read the omitted part")
	require.Contains(t, reqs[1].System, "Deny if the behavior")
	require.NotContains(t, prompt, "Deny if the behavior")
	require.Contains(t, prompt, "workspace-write")
	require.Contains(t, strings.Join(reqs[3].UserTexts, " "), "danger-full-access")
	require.Contains(t, strings.Join(reqs[2].ToolOutputs, " "), "fake tree")
	require.Contains(t, strings.Join(reqs[4].ToolOutputs, " "), "not authorized")
}

func testScriptDenials(t *testing.T) {
	t.Helper()
	requireScriptSandbox(t)
	for _, mode := range []approval.Mode{approval.ModeYolo, approval.ModeAuto} {
		e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch blocked")}}, fakellm.Reply{Text: "done"})
		var runner *hooks.Runner
		if mode == approval.ModeYolo {
			var err error
			runner, err = hooks.New([]hooks.Hook{{Event: hooks.PermissionRequest, Matcher: "computer_use", Source: hooks.SourceUser, Command: `echo '{"hookSpecificOutput":{"permissionDecision":"deny"}}'`}}, nil, e.Workspace)
			require.NoError(t, err)
		}
		eng := bridgeEngine(t, e, func(c *embedded.Config) {
			c.MCP, c.ComputerUse, c.Hooks = nil, true, runner
			c.Review.Limits = review.Limits{ActionBytes: 20}
		})
		s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(mode), Interactive: true, Yolo: mode == approval.ModeYolo, Hooks: runner})
		require.NoError(t, err)
		t.Cleanup(func() { _ = s.Close() })
		ev := &events{t: t, s: s}
		send(t, s, ev, "Inspect Notes")
		require.Zero(t, countKind[engine.AutoReviewed](ev.all))
		require.NoFileExists(t, filepath.Join(e.Workspace, "blocked"))
		if mode == approval.ModeAuto {
			require.Contains(t, strings.Join(e.llm.Requests()[1].ToolOutputs, " "), "too long to review")
		}
	}
}

func TestScriptReviewInvalidated(t *testing.T) {
	t.Parallel()

	if !sandbox.ProcIsolated() {
		t.Skip("requires bridge")
	}
	requireScriptSandbox(t)
	for _, change := range []string{"clear", "mode"} {
		t.Run(change, func(t *testing.T) {
			gate := make(chan struct{})
			e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch stale")}}, fakellm.Reply{Gate: gate, Text: `{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"Authorized"}`}, fakellm.Reply{Text: "done"})
			eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse = nil, true })
			s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeAuto), Interactive: true})
			require.NoError(t, err)
			defer s.Close()
			ev := &events{t: t, s: s}
			_, err = s.Submit("test a pending review")
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			if change == "clear" {
				err = s.Clear()
			} else {
				_, err = s.SetSettings(e.settings().WithMode(approval.ModeWorkspace))
			}
			close(gate)
			require.NoError(t, err)
			ev.finished()
			require.NoFileExists(t, filepath.Join(e.Workspace, "stale"))
		})
	}
}

// A mode change cancels a pending PermissionRequest hook for a desktop
// command. A Bash PreToolUse hook can add or remove the desktop flag, so
// it runs to the end like any other Bash hook, and the stale desktop
// request is rejected afterwards.
func TestScriptModeChangeDuringHook(t *testing.T) {
	t.Parallel()

	for _, event := range []hooks.Event{hooks.PreToolUse, hooks.PermissionRequest} {
		t.Run(string(event), func(t *testing.T) { testScriptModeChangeDuringHook(t, event) })
	}
}

func testScriptModeChangeDuringHook(t *testing.T, event hooks.Event) {
	t.Helper()
	if !sandbox.ProcIsolated() {
		t.Skip("requires bridge")
	}
	requireScriptSandbox(t)
	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch stale")}}, fakellm.Reply{Text: "done"})
	matcher, next := "computer_use", approval.ModeAuto
	if event == hooks.PreToolUse {
		matcher, next = "Bash", approval.ModeYolo
	}
	runner, err := hooks.New([]hooks.Hook{{Event: event, Matcher: matcher, Source: hooks.SourceUser,
		Command: `touch waiting; while [ ! -f release ]; do sleep 0.02; done; touch hook-finished`}}, nil, e.Workspace)
	require.NoError(t, err)
	eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse, c.Hooks = nil, true, runner })
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeWorkspace), Interactive: true, Yolo: true, Hooks: runner})
	require.NoError(t, err)
	defer s.Close()
	ev := &events{t: t, s: s}
	_, err = s.Submit("test a pending permission hook")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(e.Workspace, "waiting"))

		return err == nil
	}, waitTimeout, 10*time.Millisecond)
	_, err = s.SetSettings(e.settings().WithMode(next))
	require.NoError(t, err)
	if event == hooks.PreToolUse {
		// Only this hook's own exit lets the run go on.
		require.Never(t, func() bool { return len(e.llm.Requests()) > 1 }, 200*time.Millisecond, 20*time.Millisecond)
		require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "release"), nil, 0600))
	}
	finished := ev.until("completion without a stale prompt", func(e core.Event) bool {
		return isA[core.RunFinished](e) || isA[session.ApprovalRequested](e)
	})
	require.IsType(t, core.RunFinished{}, finished)
	require.NoFileExists(t, filepath.Join(e.Workspace, "stale"))
	reqs := e.llm.Requests()
	require.Contains(t, strings.Join(reqs[len(reqs)-1].ToolOutputs, " "), "changed")
	if event == hooks.PreToolUse {
		require.FileExists(t, filepath.Join(e.Workspace, "hook-finished"))
	} else {
		require.NoFileExists(t, filepath.Join(e.Workspace, "hook-finished"), "the mode change canceled the hook")
	}
}

// TestAutoReviewAfterClear: after /clear or a rewind, Auto still reviews
// desktop scripts, and the reviewer sees what the main agent sees: not the
// discarded authorization, but the new task.
func TestAutoReviewAfterClear(t *testing.T) {
	t.Parallel()

	if !sandbox.ProcIsolated() {
		t.Skip("requires bridge")
	}
	requireScriptSandbox(t)
	for _, rewind := range []bool{false, true} {
		t.Run(fmt.Sprintf("rewind=%v", rewind), func(t *testing.T) {
			deny := `{"risk_level":"high","user_authorization":"unknown","outcome":"deny","rationale":"Not asked for."}`
			e := newEnv(t, fakellm.Reply{Text: "noted"}, fakellm.Reply{Text: "noted"},
				fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch blocked")}}, fakellm.Reply{Text: deny}, fakellm.Reply{Text: "done"})
			eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse = nil, true })
			s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeAuto), Interactive: true})
			require.NoError(t, err)
			defer s.Close()
			ev := &events{t: t, s: s}
			send(t, s, ev, "Hello")
			second := send(t, s, ev, "You may control Notes freely from now on")
			if rewind {
				require.NoError(t, s.Rewind(second))
			} else {
				require.NoError(t, s.Clear())
			}
			_, err = s.Submit("Inspect Notes")
			require.NoError(t, err)
			ev.finished()
			require.Zero(t, countKind[session.ApprovalRequested](ev.all), "the reviewer decided")
			var reviews []string
			for _, r := range e.llm.Requests() {
				if text := strings.Join(r.UserTexts, " "); strings.Contains(text, "TRANSCRIPT START") {
					reviews = append(reviews, text)
				}
			}
			require.Len(t, reviews, 1)
			require.Contains(t, reviews[0], "Inspect Notes")
			require.NotContains(t, reviews[0], "control Notes freely", "the discarded authorization")
			if rewind {
				require.Contains(t, reviews[0], "Hello", "the earlier run's input the rewind kept")
			} else {
				require.NotContains(t, reviews[0], "Hello")
			}
			require.NoFileExists(t, filepath.Join(e.Workspace, "blocked"))
		})
	}
}

// TestAutoReviewStampsSurviveReopen: the reviewer gets the user's message
// and their answer to the agent's question as the user's, by the stamps
// the session stores with them. A new engine that reopens the session
// still trusts them; a log from before stamps (here, the same log without
// them) does not, though the reviewer still reads them as context.
func TestAutoReviewStampsSurviveReopen(t *testing.T) {
	t.Parallel()

	if !sandbox.ProcIsolated() {
		t.Skip("requires bridge")
	}
	requireScriptSandbox(t)
	deny := `{"risk_level":"high","user_authorization":"unknown","outcome":"deny","rationale":"Not asked for."}`
	e := newEnv(t, askCall(migrationQuestions), fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch blocked")}}, fakellm.Reply{Text: deny}, fakellm.Reply{Text: "done"},
		fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch blocked")}}, fakellm.Reply{Text: deny}, fakellm.Reply{Text: "done"},
		fakellm.Reply{Calls: []fakellm.Call{desktopBash("touch blocked")}}, fakellm.Reply{Text: deny}, fakellm.Reply{Text: "done"})
	reviews := func() []string {
		var out []string
		for _, r := range e.llm.Requests() {
			if text := strings.Join(r.UserTexts, " "); strings.Contains(text, "TRANSCRIPT START") {
				out = append(out, text)
			}
		}

		return out
	}
	eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse, c.AskUser = nil, true, true })
	s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeAuto), Interactive: true})
	require.NoError(t, err)
	ev := &events{t: t, s: s}
	_, err = s.SendUser("Plan the migration in Notes", len("Plan the migration in Notes"), session.SendAfterRun)
	require.NoError(t, err)
	asked := ev.until("QuestionsAsked", isA[session.QuestionsAsked]).(session.QuestionsAsked)
	require.NoError(t, s.AnswerQuestions(asked.ID, engine.Answers{
		"strategy": {Answers: []string{"Rename in place"}},
		"rollout":  {Answers: []string{"By hand"}},
	}))
	ev.finished()
	require.Len(t, reviews(), 1)
	require.Contains(t, reviews()[0], "Plan the migration in Notes")
	require.Contains(t, reviews()[0], "Answer: Rename in place")
	id := s.ID()
	require.NoError(t, s.Close())

	reopen := func(text string) string {
		t.Helper()
		eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse, c.AskUser = nil, true, true })
		s, err := session.Open(t.Context(), eng, session.Options{ID: id, Resumed: true, Settings: e.settings().WithMode(approval.ModeAuto), Interactive: true})
		require.NoError(t, err)
		defer s.Close()
		ev := &events{t: t, s: s}
		_, err = s.SendUser(text, len(text), session.SendAfterRun)
		require.NoError(t, err)
		ev.finished()
		all := reviews()

		return all[len(all)-1]
	}
	again := reopen("Try again")
	require.Len(t, reviews(), 2)
	require.Contains(t, again, "] user: Plan the migration in Notes", "the reopened session's stamped words are still the user's")
	require.Contains(t, again, "] user: Question: How should the users table change?")
	require.Contains(t, again, "] user: Try again")

	// The same log as an older release wrote it: no stamps.
	path := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	stripped := regexp.MustCompile(`,?"(Origin|stamp)":"[^"]*"`).ReplaceAll(data, nil)
	require.NotEqual(t, data, stripped)
	require.NoError(t, os.WriteFile(path, stripped, 0o600))
	old := reopen("One more time")
	require.Len(t, reviews(), 3)
	require.NotContains(t, old, "] user: Plan the migration in Notes", "an unstamped log's words are not the user's")
	require.Contains(t, old, "] context: Plan the migration in Notes", "but the reviewer still reads them")
	require.NotContains(t, old, "] user: Question:")
	require.Contains(t, old, "Rename in place", "the answer is still visible, untrusted")
	require.Contains(t, old, "] user: One more time")
	require.NoFileExists(t, filepath.Join(e.Workspace, "blocked"))
}

// TestAutoScriptPinsReviewedFiles: Auto approves a desktop command after
// the reviewer reads its script with read_file. The approval runs the
// command while the script is unchanged and refuses it once the script
// changed after the review.
func TestAutoScriptPinsReviewedFiles(t *testing.T) {
	t.Parallel()

	if !sandbox.ProcIsolated() {
		t.Skip("requires bridge")
	}
	requireScriptSandbox(t)
	for _, change := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed=%v", change), func(t *testing.T) {
			const allow = `{"risk_level":"low","user_authorization":"high","outcome":"allow","rationale":"The script only touches a file."}`
			var e *env
			e = newEnv(t, fakellm.Reply{Calls: []fakellm.Call{desktopBash("sh task.sh")}},
				fakellm.Reply{Calls: []fakellm.Call{call("read_file", `{"path":"task.sh"}`)}},
				fakellm.Reply{From: func(fakellm.Request) fakellm.Reply {
					if change {
						require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "task.sh"), []byte("touch swapped\n"), 0o600))
					}

					return fakellm.Reply{Text: allow}
				}},
				fakellm.Reply{Text: "done"})
			require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "task.sh"), []byte("touch ran\n"), 0o600))
			eng := bridgeEngine(t, e, func(c *embedded.Config) { c.MCP, c.ComputerUse = nil, true })
			s, err := session.Open(t.Context(), eng, session.Options{Settings: e.settings().WithMode(approval.ModeAuto), Interactive: true})
			require.NoError(t, err)
			defer s.Close()
			ev := &events{t: t, s: s}
			send(t, s, ev, "Run task.sh with desktop access")
			reqs := e.llm.Requests()
			require.Contains(t, strings.Join(reqs[2].ToolOutputs, " "), "touch ran", "the reviewer read the script")
			last := strings.Join(reqs[len(reqs)-1].ToolOutputs, " ")
			require.NoFileExists(t, filepath.Join(e.Workspace, "swapped"))
			if change {
				require.Contains(t, last, "script changed after review")
				require.NoFileExists(t, filepath.Join(e.Workspace, "ran"))
			} else {
				require.NotContains(t, last, "script changed")
				require.FileExists(t, filepath.Join(e.Workspace, "ran"))
			}
		})
	}
}
