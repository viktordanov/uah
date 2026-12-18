package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/config"
)

func TestTranscriptSettings(t *testing.T) {
	root := t.TempDir()
	user, ws := filepath.Join(root, "config.toml"), filepath.Join(root, "ws")
	read := func() config.Transcript {
		cfg, _, err := config.Load(user, ws)
		require.NoError(t, err)
		return cfg.Transcript
	}
	assert.True(t, read().GroupToolCallsOn())
	assert.True(t, read().PinPromptOn())
	assert.True(t, read().GroupEditsOn())
	assert.True(t, read().GroupAdvisorOn())
	assert.True(t, read().GroupAgentsOn())
	assert.False(t, read().FoldRunsOn(), "off unless set")
	write(t, user, "[transcript]\ngroup_tool_calls = false\ngroup_edits = false\ngroup_advisor = false\ngroup_agents = false\nfold_runs = false\npin_prompt = false\n[projects.\""+ws+"\"]\ntrusted = true\n")
	off := read()
	assert.False(t, off.GroupToolCallsOn())
	assert.False(t, off.GroupEditsOn())
	assert.False(t, off.GroupAdvisorOn())
	assert.False(t, off.GroupAgentsOn())
	assert.False(t, off.FoldRunsOn())
	assert.False(t, off.PinPromptOn())
	write(t, config.ProjectFile(ws), "[transcript]\npin_prompt = true\ngroup_edits = true\n")
	mixed := read()
	assert.True(t, mixed.GroupEditsOn(), "a project can override a user setting")
	assert.False(t, mixed.GroupAdvisorOn())
	assert.False(t, mixed.GroupToolCallsOn())
	assert.True(t, mixed.PinPromptOn())
}
