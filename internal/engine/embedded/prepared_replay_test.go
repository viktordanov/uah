package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestPreparedContextRewindFirstTask(t *testing.T) {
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

func TestPreparedContextInterruptedBeforeProjectCorrection(t *testing.T) {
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

func TestPreparedContextDisabledClear(t *testing.T) {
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
