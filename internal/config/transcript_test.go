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
	write(t, user, "[transcript]\ngroup_tool_calls = false\npin_prompt = false\n[projects.\""+ws+"\"]\ntrusted = true\n")
	off := read()
	assert.False(t, off.GroupToolCallsOn())
	assert.False(t, off.PinPromptOn())
	write(t, config.ProjectFile(ws), "[transcript]\npin_prompt = true\n")
	mixed := read()
	assert.False(t, mixed.GroupToolCallsOn())
	assert.True(t, mixed.PinPromptOn())
}
