package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestExecPipeWithPromptAndResume(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "read"}, fakellm.Reply{Text: "checked"})
	e, env := modelEnv(t, llm)
	res := uahWith(t, env, "first\nsecond\n", "exec", "-C", e.Workspace, "-", "take", "notes")
	require.Zero(t, res.code, res.stderr)
	assert.Equal(t, []string{"take notes\n\nfirst\nsecond"}, lastRequest(t, llm).UserTexts)
	res = uahWith(t, env, "third\n", "exec", "-", "-C", e.Workspace, "--last", "compare")
	require.Zero(t, res.code, res.stderr)
	req := lastRequest(t, llm)
	assert.Equal(t, []string{"take notes\n\nfirst\nsecond", "compare\n\nthird"}, req.UserTexts)
}

func TestExecLongPipeWithFlagsAndNoFinalNewline(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "answer"})
	e, env := modelEnv(t, llm)
	body := strings.Repeat("data\n", 1<<15) + "last"
	res := uahWith(t, env, body, "exec", "-", "-q", "--subagents", "off", "-C", e.Workspace, "compare", "-", "both")
	require.Zero(t, res.code, res.stderr)
	assert.Empty(t, res.stderr)
	assert.Equal(t, "answer\n", res.stdout)
	req := lastRequest(t, llm)
	require.Len(t, req.UserTexts, 1)
	assert.Equal(t, "compare - both\n\n"+body, req.UserTexts[0])
	assert.NotContains(t, req.ToolNames, "spawn_agent")
}

func TestExecHookProgressJSON(t *testing.T) {
	t.Parallel()
	e, env := fakeEnv(t, fakellm.Reply{Text: "done"})
	writeFile(t, filepath.Join(e.StateDir, "..", "home", "config.toml"), "[[hooks.UserPromptSubmit]]\ncommand = \"cat > /dev/null # private-hook-command\"\n")
	res := uahWith(t, env, "", "exec", "--json", "-C", e.Workspace, "hello")
	require.Zero(t, res.code, res.stderr)
	assert.NotContains(t, res.stdout, "private-hook-command")
	var outcomes []string
	for line := range strings.Lines(res.stdout) {
		var ev struct{ Type, Event, Outcome string }
		require.NoError(t, json.Unmarshal([]byte(line), &ev), line)
		if ev.Type == "hook_ran" && ev.Event == "UserPromptSubmit" {
			outcomes = append(outcomes, ev.Outcome)
		}
	}
	assert.Contains(t, outcomes, "ok")
}

func TestExecChildProgressJSON(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t,
		fakellm.Reply{Calls: []fakellm.Call{{Name: "spawn_agent", Args: `{"message":"PRIVATE-TASK check the build"}`}}},
		fakellm.Reply{From: func(req fakellm.Request) fakellm.Reply {
			var child struct {
				ID string `json:"agent_id"`
			}
			if len(req.ToolOutputs) == 0 || json.Unmarshal([]byte(req.ToolOutputs[0]), &child) != nil || child.ID == "" {
				return fakellm.Reply{Text: "missing child"}
			}
			return fakellm.Reply{Calls: []fakellm.Call{{Name: "wait_agent", Args: `{"targets":["` + child.ID + `"]}`}}}
		}},
		fakellm.Reply{Text: "done"},
	)
	llm.Route("PRIVATE-TASK", fakellm.Reply{Commands: []string{"echo PRIVATE-COMMAND"}}, fakellm.Reply{Text: "ok"})
	e, env := modelEnv(t, llm)
	res := uahWith(t, env, "", "exec", "-C", e.Workspace, "--json", "--subagents", "on", "delegate")
	require.Zero(t, res.code, res.stderr)
	var events []string
	for line := range strings.Lines(res.stdout) {
		var ev struct {
			Type string
			ID   string `json:"agent_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &ev))
		if strings.HasPrefix(ev.Type, "agent_") {
			assert.NotEmpty(t, ev.ID)
			assert.NotContains(t, line, "PRIVATE-")
			events = append(events, ev.Type)
		}
	}
	assert.Contains(t, events, "agent_updated")
	assert.Contains(t, events, "agent_tool_called")
	assert.Contains(t, events, "agent_tool_started")
	assert.Contains(t, events, "agent_tool_finished")
}

func TestExecGoalOnlyFinalAnswer(t *testing.T) {
	t.Parallel()
	for _, stream := range []bool{false, true} {
		llm := fakellm.New(t,
			fakellm.Reply{Text: "intermediate answer"},
			fakellm.Reply{Calls: []fakellm.Call{{Name: goal.UpdateToolName, Args: `{"status":"complete"}`}}},
			fakellm.Reply{Text: "completed answer"},
		)
		e, env := modelEnv(t, llm)
		home := filepath.Join(e.StateDir, "..", "home")
		require.NoError(t, os.MkdirAll(home, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[goals]\nturns_per_run=1\n"), 0o600))
		out := filepath.Join(t.TempDir(), "answer")
		args := []string{"exec", "-C", e.Workspace, "--goal", "-o", out}
		if stream {
			args = append(args, "--json")
		}
		res := uahWith(t, env, "ship it\n", append(args, "-")...)
		require.Zero(t, res.code, res.stderr)
		require.Len(t, llm.Requests(), 3)
		require.Contains(t, llm.Requests()[0].UserTexts, goal.UserSet("ship it", ""))
		answer, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Equal(t, "completed answer", string(answer))
		if !stream {
			assert.Equal(t, "completed answer\n", res.stdout)
			continue
		}
		var events []string
		for line := range strings.Lines(res.stdout) {
			var ev struct{ Type string }
			require.NoError(t, json.Unmarshal([]byte(line), &ev), line)
			if ev.Type == "goal_continued" || ev.Type == "run_finished" || ev.Type == "idle" {
				events = append(events, ev.Type)
			}
		}
		assert.Equal(t, []string{"goal_continued", "run_finished", "goal_continued", "run_finished", "idle"}, events)
	}
}

func TestExecGoalRequiresCompletion(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "still working"})
	e, env := modelEnv(t, llm)
	home := filepath.Join(e.StateDir, "..", "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[goals]\nmax_continuations=1\n"), 0o600))
	out := filepath.Join(t.TempDir(), "answer")
	res := uahWith(t, env, "", "exec", "-C", e.Workspace, "--goal", "-q", "-o", out, "never finish")
	assert.Equal(t, 1, res.code, res.stderr)
	assert.Contains(t, res.stderr, "goal stopped before completion")
	assert.Empty(t, res.stdout)
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Empty(t, b)
	assert.Len(t, llm.Requests(), 1)
}

func TestExecGoalStopped(t *testing.T) {
	t.Parallel()
	for _, status := range []goal.Status{goal.StatusPaused, goal.StatusBlocked, goal.StatusBudgetLimited} {
		t.Run(string(status), func(t *testing.T) {
			reply := fakellm.Reply{Text: "not the final answer"}
			var script []fakellm.Reply
			if status != goal.StatusBudgetLimited {
				script = []fakellm.Reply{{Calls: []fakellm.Call{{Name: goal.UpdateToolName, Args: "{\"status\":\"" + string(status) + "\"}"}}}}
			}
			llm := fakellm.New(t, append(script, reply)...)
			e, env := modelEnv(t, llm)
			if status == goal.StatusBudgetLimited {
				writeFile(t, filepath.Join(e.StateDir, "..", "home", "config.toml"), "[goals]\nmax_goal_token_budget=1\n")
			}
			out := filepath.Join(t.TempDir(), "answer")
			writeFile(t, out, "old answer")
			res := uahWith(t, env, "objective", "exec", "-", "--goal", "-C", e.Workspace, "-q", "-o", out)
			assert.Equal(t, 1, res.code, res.stderr)
			assert.Contains(t, res.stderr, "goal stopped before completion ("+status.Label()+")")
			assert.Empty(t, res.stdout)
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Empty(t, data)
		})
	}
}

func TestExecSubagentsFlagRespectsToolPolicy(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t)
	e, env := modelEnv(t, llm)
	res := uahWith(t, env, "", "exec", "-C", e.Workspace, "--subagents", "off", "hello")
	require.Zero(t, res.code, res.stderr)
	assert.NotContains(t, lastRequest(t, llm).ToolNames, "spawn_agent")
	home := filepath.Join(e.StateDir, "..", "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[agents]\nenabled=false\n"), 0o600))
	for _, tc := range []struct {
		args    []string
		allowed bool
	}{
		{[]string{"--subagents", "on"}, true},
		{nil, false},
		{[]string{"--subagents", "on", "--deny-tools", "spawn_agent"}, false},
		{[]string{"--subagents", "off"}, false},
	} {
		args := append([]string{"exec", "-C", e.Workspace}, tc.args...)
		res := uahWith(t, env, "", append(args, "hello")...)
		require.Zero(t, res.code, res.stderr)
		_, ok := lastRequest(t, llm).Tools["spawn_agent"]
		assert.Equal(t, tc.allowed, ok, tc.args)
	}
	writeFile(t, filepath.Join(home, "config.toml"), "[agents]\nmax_depth=0\n")
	res = uahWith(t, env, "", "exec", "-C", e.Workspace, "--subagents", "on", "hello")
	require.Zero(t, res.code, res.stderr)
	assert.NotContains(t, lastRequest(t, llm).ToolNames, "spawn_agent")
}
