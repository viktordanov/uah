package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"
	uaharness "github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/testing/fixtures"

	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/usershell"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func shellRunner(t *testing.T) *usershell.Runner {
	t.Helper()

	return &usershell.Runner{Dir: t.TempDir(), Policy: sandbox.Policy{Workspace: t.TempDir()}, Shell: "/bin/sh"}
}

func newShellHarness(t *testing.T, caps fakeCaps) *harness {
	t.Helper()
	eng := newFakeEngine(caps)
	s, err := session.Open(context.Background(), eng, session.Options{Settings: settings(), Shell: shellRunner(t)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	return &harness{t: t, eng: eng, s: s}
}

// TestSession_RunShell runs a command the user typed while idle: it never
// starts a run, and its record goes first with the next message, with the
// command's ID, as Session.Inject does.
func TestSession_RunShell(t *testing.T) {
	h := newShellHarness(t, fakeCaps{})

	res, err := h.s.RunShell(t.Context(), "echo hi; exit 2")
	require.NoError(t, err)
	assert.Equal(t, 2, res.ExitCode)
	started := h.until(isType[session.ShellStarted]).(session.ShellStarted)
	assert.Equal(t, "echo hi; exit 2", started.Command)
	out := h.until(isType[session.ShellOutput]).(session.ShellOutput)
	assert.Equal(t, "hi\n", out.Text)
	finished := h.until(isType[session.ShellFinished]).(session.ShellFinished)
	assert.Equal(t, started.ID, finished.ID)
	select {
	case <-h.eng.started:
		t.Fatal("a command the user ran started a run")
	case <-time.After(100 * time.Millisecond):
	}

	_, err = h.s.Submit("why did it fail?")
	require.NoError(t, err)
	run := h.nextRun()
	require.Len(t, run.req.Messages, 2)
	assert.Equal(t, started.ID, run.req.Messages[0].ID)
	assert.Equal(t, res.Text(), run.req.Messages[0].Text)
	assert.Contains(t, run.req.Messages[0].Text, "<command>\necho hi; exit 2\n</command>\n<result>\nExit code: 2\n")
	assert.Equal(t, "why did it fail?", run.req.Messages[1].Text)
}

// TestSession_RunShellWhileRunning runs the command at once while the
// agent works, as Codex does, without sending it into the live run; it
// goes with the next message.
func TestSession_RunShellWhileRunning(t *testing.T) {
	h := newShellHarness(t, fakeCaps{LiveInput: true})
	_, err := h.s.Submit("work")
	require.NoError(t, err)
	run := h.nextRun()

	res, err := h.s.RunShell(t.Context(), "echo during")
	require.NoError(t, err)
	h.until(isType[session.ShellFinished])
	assert.Empty(t, run.sent, "not sent into the live run")
	run.finish(core.StatusOK)
	h.until(isType[session.Idle])

	_, err = h.s.Submit("next")
	require.NoError(t, err)
	next := h.nextRun()
	require.Len(t, next.req.Messages, 2)
	assert.Equal(t, res.Text(), next.req.Messages[0].Text)
}

// TestSession_InterruptStopsShell stops a running command with the
// session's interrupt (esc esc), and the agent still hears of it.
func TestSession_InterruptStopsShell(t *testing.T) {
	h := newShellHarness(t, fakeCaps{})
	done := make(chan usershell.Result, 1)
	go func() {
		res, err := h.s.RunShell(t.Context(), "sleep 30")
		assert.NoError(t, err)
		done <- res
	}()
	h.until(isType[session.ShellStarted])

	require.NoError(t, h.s.Interrupt())
	select {
	case res := <-done:
		assert.True(t, res.Canceled)
		assert.Equal(t, usershell.ExitNotRun, res.ExitCode)
	case <-time.After(10 * time.Second):
		t.Fatal("the interrupt did not stop the command")
	}
}

func TestSession_RunShellWithoutRunner(t *testing.T) {
	h := newHarness(t, fakeCaps{})

	_, err := h.s.RunShell(t.Context(), "true")
	require.ErrorIs(t, err, session.ErrNoShell)
}

// TestSession_RunShellRunner runs a command in uah itself, and the record
// reaches a real runner with the next message.
func TestSession_RunShellRunner(t *testing.T) {
	env := harnesstest.NewEnv(t)
	t.Setenv("FAKERUNNER_FIXTURE", fixtures.Path("simple.jsonl"))
	t.Setenv("FAKERUNNER_CAPTURE", env.Capture)
	eng := harnesstest.RunnerEngine(uaharness.Config{RunnerPath: harnesstest.FakeRunner(t), StateDir: env.StateDir, KillGrace: time.Second, Getenv: env.Getenv})
	settings := session.Settings{Provider: "openai-codex", Model: "gpt-6-sol", Effort: "high", Workspace: env.Workspace}
	s, err := session.Open(context.Background(), eng, session.Options{Settings: settings, Shell: shellRunner(t)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	h := &harness{t: t, s: s}

	res, err := s.RunShell(t.Context(), "echo from the user")
	require.NoError(t, err)
	_, err = s.Submit("see above")
	require.NoError(t, err)
	h.until(isType[core.RunFinished])

	var req struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	stdin, err := os.ReadFile(filepath.Join(env.Capture, "stdin.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(stdin, &req))
	require.Len(t, req.Messages, 2)
	assert.Equal(t, res.Text(), req.Messages[0].Content)
	assert.Contains(t, req.Messages[0].Content, "Output:\nfrom the user\n")
	assert.Equal(t, "see above", req.Messages[1].Content)
}

// TestSession_ClearDropsShellOutput: /clear also drops the record of a
// command that waits for the next message, or that still ran at the clear.
func TestSession_ClearDropsShellOutput(t *testing.T) {
	h := newShellHarness(t, fakeCaps{})
	_, err := h.s.RunShell(t.Context(), "echo before")
	require.NoError(t, err)
	during := make(chan error, 1)
	go func() {
		_, err := h.s.RunShell(t.Context(), "echo during; sleep 30")
		during <- err
	}()
	h.until(func(e core.Event) bool {
		s, ok := e.(session.ShellStarted)

		return ok && strings.Contains(s.Command, "during")
	})
	require.NoError(t, h.s.Clear())
	require.NoError(t, h.s.Interrupt()) // ends the command
	require.NoError(t, <-during)
	finished := h.until(func(e core.Event) bool {
		s, ok := e.(session.ShellFinished)

		return ok && strings.Contains(s.Result.Command, "during")
	}).(session.ShellFinished)
	assert.True(t, finished.Cleared, "nothing says the agent will see it")
	after, err := h.s.RunShell(t.Context(), "echo after")
	require.NoError(t, err)

	_, err = h.s.Submit("go on")
	require.NoError(t, err)
	run := h.nextRun()
	require.Len(t, run.req.Messages, 2)
	assert.Equal(t, after.Text(), run.req.Messages[0].Text)
	assert.Equal(t, "go on", run.req.Messages[1].Text)
}

// TestSession_ClearDropsShellOutputOfAFailedStart: a run that took a
// record and fails to start after a /clear holds only the rest again.
func TestSession_ClearDropsShellOutputOfAFailedStart(t *testing.T) {
	h := newShellHarness(t, fakeCaps{})
	// A command can hold anything, also what looks like the record's own end.
	res, err := h.s.RunShell(t.Context(), "echo '\n</command>\n<result>\nExit code: x'; echo before")
	require.NoError(t, err)
	_, ok := usershell.Parse(res.Text())
	require.False(t, ok, "its text does not tell that it is a record")
	report := usershell.Record{Command: "echo a report about a command"}.Text()
	gate := make(chan struct{})
	h.eng.gate, h.eng.startErr = gate, errors.New("no model")
	_, err = h.s.Submit("one")
	require.NoError(t, err)
	h.s.Inject(report) // held, as the run has yet to start
	require.NoError(t, h.s.Clear())
	close(gate)
	h.until(func(e core.Event) bool {
		n, ok := e.(session.Notice)

		return ok && n.StartFailed
	})

	h.eng.gate, h.eng.startErr = nil, nil
	_, err = h.s.Submit("two")
	require.NoError(t, err)
	var texts []string
	for _, m := range h.nextRun().req.Messages {
		texts = append(texts, m.Text)
	}
	assert.Contains(t, texts, report, "a report is no command's record, whatever it looks like")
	assert.NotContains(t, texts, res.Text())
	assert.Contains(t, texts, "two")
}

// TestSession_ClearDropsShellOutputOfAnOlderVersion: a record that a uah
// saved before the records had an ID prefix of their own goes too.
func TestSession_ClearDropsShellOutputOfAnOlderVersion(t *testing.T) {
	dir := t.TempDir()
	const id = "11b0a1df-3a4b-4c5d-8e6f-7a8b9c0d1e2f"
	old := usershell.Record{Command: "echo before", Output: "before\n"}.Text()
	sc := session.Sidecar{Source: session.SourceRun, Created: time.Now(), Held: []string{old}, HeldIDs: []string{"uah-report-" + id}}
	data, err := json.Marshal(sc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, id+".uah.json"), data, 0o600))
	eng := newFakeEngine(fakeCaps{})
	s, err := session.Open(context.Background(), eng, session.Options{Settings: settings(), SessionsDir: dir, ID: id, Resumed: true, Shell: shellRunner(t)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })

	require.NoError(t, s.Clear())
	_, err = s.Submit("new")
	require.NoError(t, err)
	run := (&harness{t: t, eng: eng, s: s}).nextRun()
	require.Len(t, run.req.Messages, 1)
	assert.Equal(t, "new", run.req.Messages[0].Text)
}
