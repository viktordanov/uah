package session_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	uagent "github.com/viktordanov/uah-core/run/harness"

	"github.com/viktordanov/uah/internal/hooks"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

func withHooks(t *testing.T, hs ...hooks.Hook) *harness {
	t.Helper()
	for i := range hs {
		hs[i].Source = hooks.SourceUser
	}
	runner, err := hooks.New(hs, nil, t.TempDir())
	require.NoError(t, err)
	eng := newFakeEngine(fakeCaps{})
	s, err := session.Open(context.Background(), eng, session.Options{Settings: settings(), Hooks: runner})
	require.NoError(t, err)
	h := &harness{t: t, eng: eng, s: s}
	t.Cleanup(func() { _ = s.Close() })

	return h
}

func TestHooks_ScriptedDesktopCompletion(t *testing.T) {
	out := filepath.Join(t.TempDir(), "post.json")
	h := withHooks(t, hooks.Hook{Event: hooks.PostToolUse, Matcher: "computer_use", Command: "cat >> " + out},
		hooks.Hook{Event: hooks.Stop, Command: "true"})
	_, err := h.s.Submit("inspect")
	require.NoError(t, err)
	run := h.nextRun()
	run.opts.ScriptedDesktopFinished(core.ToolFinished{CallID: "bridge-1", Detail: "failed"}, `{"action":"inspect","app":"After"}`)
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"tool_input":{"action":"inspect","app":"After"}`)
	assert.Contains(t, string(data), `"tool_use_id":"bridge-1"`)
	assert.Contains(t, string(data), `"success":false`)
}

func TestHooks_DesktopInputSurvivesRefusedSteer(t *testing.T) {
	out := filepath.Join(t.TempDir(), "post.json")
	h := withHooks(t, hooks.Hook{Event: hooks.PostToolUse, Command: "cat >> " + out},
		hooks.Hook{Event: hooks.Stop, Command: "true"})
	_, err := h.s.Submit("list apps")
	require.NoError(t, err)
	run := h.nextRun()
	run.sink(core.ToolCalled{CallID: "same", Name: "computer_use", Arguments: `{"action":"inspect","app":"Before"}`})
	run.sink(core.ToolStarted{CallID: "same", OpID: "desktop", Name: "computer_use"})
	run.sink(core.ToolCalled{CallID: "same", Name: "Bash", Arguments: `{"command":"date"}`})
	run.sink(core.ToolFinished{CallID: "same", Name: "Bash", Detail: toolpolicy.Refused})
	run.opts.DesktopDispatched("desktop", `{"action":"list_apps"}`)
	run.sink(core.ToolFinished{CallID: "same", OpID: "desktop", Name: "computer_use", OK: true})
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"tool_input":{"action":"list_apps"}`)
	assert.NotContains(t, string(data), "Bash")
}

func TestHooks_ConcurrentCommandsWithSameCallID(t *testing.T) {
	for _, order := range [][]string{{"new", "old"}, {"old", "new"}} {
		t.Run(order[0]+" first", func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "post.json")
			h := withHooks(t, hooks.Hook{Event: hooks.PostToolUse, Command: "cat >> " + out},
				hooks.Hook{Event: hooks.Stop, Command: "true"})
			_, err := h.s.Submit("work")
			require.NoError(t, err)
			run := h.nextRun()
			decoder := uagent.NewDecoder()
			emit := func(line string) {
				for _, event := range decoder.Decode([]byte(line)) {
					run.sink(event)
				}
			}
			status := func(op, state string) {
				emit(`{"Kind":"tool_call_status","Data":{"CallID":"same","Operations":[{"ID":"` + op + `","Type":"shell","Status":"` + state + `"}]}}`)
			}
			emit(`{"Kind":"model_response","Data":{"Response":{"Output":[{"Type":"tool_call","Data":{"CallID":"same","Name":"Bash","Arguments":"{\"command\":\"old\"}"}}]}}}`)
			status("old", "ready")
			emit(`{"Kind":"model_response","Data":{"Response":{"Output":[{"Type":"tool_call","Data":{"CallID":"same","Name":"computer_use"}},{"Type":"tool_call","Data":{"CallID":"same","Name":"Bash","Arguments":"{\"command\":\"new\"}"}}]}}}`)
			status("new", "ready")
			for _, op := range order {
				status(op, "completed")
			}
			run.finish(core.StatusOK)
			h.until(isType[session.Idle])
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			parts := strings.Split(string(data), `"tool_input":{"command":"`)
			require.Len(t, parts, 3)
			for i, op := range order {
				require.True(t, strings.HasPrefix(parts[i+1], op+`"`), string(data))
			}
		})
	}
}

func TestHooks_UserPromptSubmit(t *testing.T) {
	h := withHooks(t, hooks.Hook{
		Event:   hooks.UserPromptSubmit,
		Command: `grep -q secret && { echo 'no secrets in prompts' >&2; exit 2; } || echo 'Today is Tuesday.'`,
	})

	blocked, err := h.s.Submit("the secret is 42")
	require.NoError(t, err)
	failed := h.until(isType[session.InputFailed]).(session.InputFailed)
	assert.Equal(t, []string{blocked.ID}, failed.IDs)
	assert.Contains(t, failed.Reason, "no secrets in prompts")
	h.until(isType[session.Idle])

	_, err = h.s.Submit("what day is it?")
	require.NoError(t, err)
	run := h.nextRun()
	require.Len(t, run.req.Messages, 1)
	input := run.req.Messages[0]
	assert.Equal(t, "what day is it?", session.UserText(input.ID, input.Text))
	assert.Equal(t, []string{"what day is it?\n\nToday is Tuesday."}, texts(run.req.Messages), "plain stdout is added as context")
	ran := h.until(isType[session.HookRan]).(session.HookRan)
	assert.Equal(t, "UserPromptSubmit", ran.Event)
}

func TestHooks_KeepOrderWhileChecking(t *testing.T) {
	h := withHooks(t, hooks.Hook{Event: hooks.UserPromptSubmit, Command: "sleep 0.2"})
	_, err := h.s.Submit("first")
	require.NoError(t, err)
	_, err = h.s.Submit("second")
	require.NoError(t, err)

	run := h.nextRun()
	assert.Equal(t, []string{"first"}, texts(run.req.Messages))
	run.finish(core.StatusOK)
	run = h.nextRun()
	assert.Equal(t, []string{"second"}, texts(run.req.Messages))
}

func TestHooks_StopContinuesTheAgent(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "once")
	// Block the first stop only: the hook asks for tests, then lets the agent stop.
	h := withHooks(t, hooks.Hook{
		Event:   hooks.Stop,
		Command: `if [ -e ` + marker + ` ]; then exit 0; fi; touch ` + marker + `; echo '{"decision":"block","reason":"Now run the tests."}'`,
	})
	_, err := h.s.Submit("fix it")
	require.NoError(t, err)
	h.nextRun().finish(core.StatusOK)

	next := h.nextRun()
	assert.Equal(t, []string{"Now run the tests."}, texts(next.req.Messages))
	assert.True(t, session.IsReportID(next.req.Messages[0].ID))
	next.finish(core.StatusOK)
	h.until(isType[session.Idle])
	_, err = os.Stat(marker)
	require.NoError(t, err)
}

func TestHooks_StopLoopIsCapped(t *testing.T) {
	h := withHooks(t, hooks.Hook{Event: hooks.Stop, Command: `echo '{"decision":"block","reason":"again"}'`})
	_, err := h.s.Submit("go")
	require.NoError(t, err)
	for range 6 { // the first run and five continuations
		h.nextRun().finish(core.StatusOK)
	}
	notice := h.until(func(e core.Event) bool {
		n, ok := e.(session.Notice)

		return ok && n.Level == "warning"
	}).(session.Notice)
	assert.Contains(t, notice.Message, "5 times in a row")
	h.until(isType[session.Idle])
}

func TestHooks_SessionStartContextAndPostToolUse(t *testing.T) {
	out := filepath.Join(t.TempDir(), "post.json")
	h := withHooks(t,
		hooks.Hook{Event: hooks.SessionStart, Command: `echo '{"hookSpecificOutput":{"additionalContext":"Branch: main"},"systemMessage":"hello from a hook"}'`},
		hooks.Hook{Event: hooks.PostToolUse, Matcher: "Bash", Command: "cat > " + out},
	)
	notice := h.until(isType[session.Notice]).(session.Notice)
	assert.Equal(t, "hello from a hook", notice.Message)

	_, err := h.s.Submit("status?")
	require.NoError(t, err)
	run := h.nextRun()
	assert.Equal(t, []string{"status?\n\nBranch: main"}, texts(run.req.Messages))

	run.sink(core.ToolCalled{At: time.Now(), CallID: "c1", Name: "Bash", Label: "ls", Arguments: `{"command":"ls"}`})
	run.sink(core.ToolFinished{At: time.Now(), CallID: "c1", OK: true, Detail: "exit 0"})
	h.until(func(e core.Event) bool {
		r, ok := e.(session.HookRan)

		return ok && r.Event == "PostToolUse" && r.Outcome != "running"
	})
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"tool_input":{"command":"ls"}`)
	assert.Contains(t, string(data), `"tool_response":{"success":true,"detail":"exit 0"}`)
}

// TestHooks_ANotificationHeldBehindABlockedPromptStartsItsRun: a
// notification that arrives while a prompt's hooks run waits for them, and
// when the hook blocks the prompt, it starts its run.
func TestHooks_ANotificationHeldBehindABlockedPromptStartsItsRun(t *testing.T) {
	h := withHooks(t, hooks.Hook{Event: hooks.UserPromptSubmit, Command: `sleep 0.3; echo 'not now' >&2; exit 2`})
	_, err := h.s.Submit("blocked")
	require.NoError(t, err)
	_, live := h.s.Inject("a shell ended")
	assert.False(t, live, "held while the prompt's hooks run")
	h.until(isType[session.InputFailed])

	run := h.nextRun()
	assert.Equal(t, []string{"a shell ended"}, texts(run.req.Messages))
	run.finish(core.StatusOK)
}

// TestHooks_AWithdrawnNotificationStartsNoRun: a notification withdrawn
// while it waited behind a prompt's hooks starts no run when the hook
// blocks the prompt.
func TestHooks_AWithdrawnNotificationStartsNoRun(t *testing.T) {
	h := withHooks(t, hooks.Hook{Event: hooks.UserPromptSubmit, Command: `sleep 0.3; echo 'not now' >&2; exit 2`})
	_, err := h.s.Submit("blocked")
	require.NoError(t, err)
	withdraw, _ := h.s.Inject("a shell ended")
	withdraw()
	h.until(isType[session.InputFailed])
	h.until(isType[session.Idle])
	select {
	case r := <-h.eng.started:
		t.Fatalf("no run should start, got %v", texts(r.req.Messages))
	case <-time.After(200 * time.Millisecond):
	}
}

// TestHooks_ANotificationRunVoidsAPendingStopHook: a notification that
// starts a run while the last run's Stop hook runs voids the hook, so its
// block does not start another run after the user stops the new one.
func TestHooks_ANotificationRunVoidsAPendingStopHook(t *testing.T) {
	h := withHooks(t, hooks.Hook{Event: hooks.Stop, Command: `sleep 0.5; echo '{"decision":"block","reason":"keep going"}'`})
	_, err := h.s.Submit("work")
	require.NoError(t, err)
	h.nextRun().finish(core.StatusOK)
	h.until(isType[core.RunFinished])
	time.Sleep(100 * time.Millisecond) // the run ended; its Stop hook runs for 0.5 s

	_, live := h.s.Inject("a shell ended") // while the Stop hook runs
	assert.True(t, live)
	woken := h.nextRun()
	assert.Equal(t, []string{"a shell ended"}, texts(woken.req.Messages))
	require.NoError(t, h.s.Interrupt())
	h.until(isType[session.Idle])

	select {
	case r := <-h.eng.started:
		t.Fatalf("the old Stop hook started a run after the user's stop: %v", texts(r.req.Messages))
	case <-time.After(time.Second):
	}
}
