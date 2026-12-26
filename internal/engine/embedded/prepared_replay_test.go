package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextRewindFirstTask(t *testing.T) {
	t.Parallel()

	for _, afterClear := range []bool{false, true} {
		name := "first"
		if afterClear {
			name = "after clear"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
			ruleFile(t, e.Workspace, "api/AGENTS.md", "old API rules")
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			s, ev := preparedSession(t, cfg, settings, "")
			if afterClear {
				send(t, s, ev, "prior task")
				require.NoError(t, s.Clear())
			}
			first := send(t, s, ev, "check api/main.go")
			require.NoError(t, s.Rewind(first))
			id := s.ID()
			require.NoError(t, s.Close())

			ruleFile(t, e.Workspace, "api/AGENTS.md", "new API rules")
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "check docs/guide.md")
			req := e.llm.Requests()
			require.GreaterOrEqual(t, len(req), 2)
			initial, last := req[len(req)-2], req[len(req)-1]
			require.Len(t, initial.DeveloperTexts, 2)
			assert.Contains(t, initial.DeveloperTexts[1], "old API rules")
			assert.Equal(t, []string{initial.DeveloperTexts[0]}, last.DeveloperTexts)
			assert.Equal(t, []string{"check docs/guide.md"}, last.UserTexts)
		})
	}
}

func TestPreparedRewindKeepsSessionCorrectionsInTranscript(t *testing.T) {
	t.Parallel()

	ok := fakellm.Reply{Text: "done"}
	e := newEnv(t, ok, ok, ok)
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	id := s.ID()
	require.NoError(t, s.Close())

	ruleFile(t, e.Workspace, "api/AGENTS.md", "old API rules")
	settings = settings.WithMode(approval.ModeReadOnly)
	s, ev = preparedSession(t, cfg, settings, id)
	msg := send(t, s, ev, "check api/main.go")
	var permissions, directory string
	for _, evt := range ev.all {
		if m, ok := evt.(core.DeveloperMessage); ok {
			switch topic := contextprep.Topic(m.Text); topic {
			case contextprep.SandboxTopic:
				permissions = "msg:" + m.ID
			default:
				if contextprep.IsTaskUpdate(m.Text) {
					directory = "msg:" + m.ID
				}
			}
		}
	}
	require.NotEmpty(t, permissions)
	require.NotEmpty(t, directory)
	require.NoError(t, s.Rewind(msg))
	ev.until("rewound", isA[engine.Rewound])
	require.NoError(t, s.Close())
	runs, err := session.Load(e.StateDir, id)
	require.NoError(t, err)
	view, _ := state.Reduce(state.New(time.Now()), state.HistoryLoaded{SessionID: id, Runs: runs})

	// The following request and the transcript must agree about the task.
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "unrelated")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "old API rules")
	for _, text := range req[2].DeveloperTexts {
		require.NotContains(t, text, "old API rules")
	}
	require.Negative(t, view.Order("msg:"+msg))
	i := view.Order(permissions)
	require.GreaterOrEqual(t, i, 0)
	require.Nil(t, view.ToolGroup(&view.Items[i]))
	require.Negative(t, view.Order(directory), "task rules persisted in transcript after leaving the model context")
}

func TestPreparedRewindBatchDropsOnlyTaskRules(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	finish := sync.OnceFunc(func() { close(gate) })
	defer finish()
	e := newEnv(t, fakellm.Reply{Text: "initial", Gate: gate}, fakellm.Reply{Text: "batch"}, fakellm.Reply{Text: "edited"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "old API rules")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	id := s.ID()
	_, err := s.Submit("wait")
	require.NoError(t, err)
	waitSeen(t, e.llm, 1)
	first, err := s.SendWithContext("keep this", len("keep this"), session.SendAfterRun)
	require.NoError(t, err)
	last, err := s.Submit("inspect api/main.go")
	require.NoError(t, err)
	finish()
	ev.finished()
	ev.finished()
	ev.idle()
	var rule string
	for _, evt := range ev.all {
		if m, ok := evt.(core.DeveloperMessage); ok && contextprep.IsTaskUpdate(m.Text) {
			rule = "msg:" + m.ID
		}
	}
	require.NotEmpty(t, rule)
	require.NoError(t, s.Rewind(last.ID))
	ev.until("rewound", isA[engine.Rewound])
	require.NoError(t, s.Close())
	runs, err := session.Load(e.StateDir, id)
	require.NoError(t, err)
	view, _ := state.Reduce(state.New(time.Now()), state.HistoryLoaded{SessionID: id, Runs: runs})
	require.Negative(t, view.Order("msg:"+last.ID))
	kept := view.Order("msg:" + first.ID)
	require.GreaterOrEqual(t, kept, 0)
	require.Equal(t, "keep this", view.Items[kept].Text)
	require.Equal(t, "msg:"+first.ID, view.PromptAt(kept).Key)
	require.Negative(t, view.Order(rule), "the earlier queued prompt must not strand the task rules")
}

func TestPreparedContextInterruptedBeforeProjectCorrection(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	ruleFile(t, e.Workspace, "AGENTS.md", "root instructions absent from host")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "first")
	id := s.ID()
	require.NoError(t, s.Close())
	path := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
	log, err := os.ReadFile(path)
	require.NoError(t, err)
	pos := bytes.Index(log, []byte("uah-context-v1:"))
	require.NotEqual(t, -1, pos)
	end := bytes.IndexByte(log[pos:], '\n')
	require.Positive(t, end)
	// Model an interrupted recordInputs. Only the baseline is durable.
	require.NoError(t, os.WriteFile(path, log[:pos+end+1], 0o600))
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "resume")
	send(t, s, ev, "continue")
	req := e.llm.Requests()
	require.Len(t, req, 3)
	require.Len(t, req[0].DeveloperTexts, 2)
	assert.Contains(t, req[0].DeveloperTexts[1], "root instructions absent from host")
	assert.Equal(t, req[0].DeveloperTexts, req[1].DeveloperTexts)
	assert.Equal(t, req[1].DeveloperTexts, req[2].DeveloperTexts)
}

// An initially omitted baseline has no explicit withdrawal message.
func TestPreparedContextOmittedBaselinePaths(t *testing.T) {
	t.Parallel()

	for _, initial := range []string{"disabled", "empty baseline", "replacement prompt"} {
		t.Run(initial, func(t *testing.T) {
			e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"})
			cfg := preparedConfig(e)
			cfg.HostPrompt = "base"
			cfg.InstructionsOff = initial != "replacement prompt"
			if initial == "empty baseline" {
				cfg.ContextModules.UserDir = disabledModules(t)
			}
			settings := e.settings()
			settings.SystemPrompt = cfg.HostPrompt
			if initial == "replacement prompt" {
				settings.SystemPrompt = "replacement"
			}
			ruleFile(t, e.Workspace, "private/AGENTS.md", "old task only")
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "check private/a.go")
			id := s.ID()
			require.NoError(t, s.Close())

			cfg.InstructionsOff = false
			settings.SystemPrompt = cfg.HostPrompt
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "check public/b.go")
			require.NoError(t, s.Close())
			// A continuation may discover new rules for tasks after
			// instruction discovery returned, even in a new directory.
			ruleFile(t, e.Workspace, "public/AGENTS.md", "new task only")
			s, ev = preparedSession(t, cfg, settings, id)
			send(t, s, ev, "continue")
			send(t, s, ev, "now check private/a.go")
			req := e.llm.Requests()
			require.Len(t, req, 4)
			for i, r := range req[:3] {
				assert.NotContains(t, strings.Join(r.DeveloperTexts, "\n"), "old task only", "request %d", i+1)
			}
			assert.Contains(t, strings.Join(req[2].DeveloperTexts, "\n"), "new task only")
			assert.Equal(t, 1, strings.Count(strings.Join(req[3].DeveloperTexts, "\n"), "old task only"))
		})
	}
}

func TestPreparedContextDisabledClear(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "summary"}, fakellm.Reply{Text: "three"}, fakellm.Reply{Text: "four"}, fakellm.Reply{Text: "five"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API before")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "check api/main.go")
	id := s.ID()
	require.NoError(t, s.Close())

	cfg.ContextPreparation = false
	s, ev = preparedSession(t, cfg, settings, id)
	require.NoError(t, s.Clear())
	send(t, s, ev, "after clear")
	require.NoError(t, s.Compact())
	send(t, s, ev, "after summary")
	require.NoError(t, s.Close())

	ruleFile(t, e.Workspace, "api/AGENTS.md", "API after")
	cfg.ContextPreparation = true
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "other task")
	send(t, s, ev, "continue")
	req := e.llm.Requests()
	require.Len(t, req, 6)
	assert.Contains(t, strings.Join(req[0].DeveloperTexts, "\n"), "API before")
	assert.Equal(t, []string{"after clear"}, req[1].UserTexts)
	assert.Empty(t, req[1].DeveloperTexts)
	assert.Empty(t, req[3].DeveloperTexts)
	require.Len(t, req[4].DeveloperTexts, 1)
	assert.True(t, contextprep.IsPrepared(req[4].DeveloperTexts[0]))
	assert.Equal(t, req[4].DeveloperTexts, req[5].DeveloperTexts)
}

func TestPreparedContextDisabledLiveClear(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	e := newEnv(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Commands: []string{"echo live"}, Gate: gate}, fakellm.Reply{Text: "done"}, fakellm.Reply{Text: "again"})
	ruleFile(t, e.Workspace, "api/AGENTS.md", "API before")
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "check api/main.go")
	id := s.ID()
	require.NoError(t, s.Close())

	cfg.ContextPreparation = false
	s, ev = preparedSession(t, cfg, settings, id)
	_, err := s.Submit("check")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	require.NoError(t, s.Clear())
	close(gate)
	ev.finished()
	ev.idle()
	require.NoError(t, s.Close())

	cfg.ContextPreparation = true
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "other task")
	req := e.llm.Requests()
	require.Len(t, req, 4)
	assert.Contains(t, strings.Join(req[1].DeveloperTexts, "\n"), "API before")
	assert.Empty(t, req[2].DeveloperTexts)
	require.Len(t, req[3].DeveloperTexts, 1)
	assert.True(t, contextprep.IsPrepared(req[3].DeveloperTexts[0]))
}
