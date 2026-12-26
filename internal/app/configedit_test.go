package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/mcp"
)

// TestConfigEditsAtTheSameTime runs every editor of the user file at once.
// Each takes its own lock, as another process would: every change that
// reported success is in the file, and undoing a refused /config save takes
// no other change with it. uah config update writes through a symlink from
// another folder, while the others name the file itself.
func TestConfigEditsAtTheSameTime(t *testing.T) {
	const n = 12
	dir := t.TempDir()
	in := app.Inputs{ConfigPath: filepath.Join(dir, "config.toml"), StateDir: t.TempDir(), Workspace: t.TempDir(), MaxDisk: "5G"}
	var file strings.Builder
	file.WriteString("provider = \"ollama\"\n\n[mcp_servers.docs]\ncommand = \"docs\"\n")
	for i := range n {
		fmt.Fprintf(&file, "\n[mcp_servers.old%d]\ncommand = \"old\"\n", i)
	}
	require.NoError(t, os.WriteFile(in.ConfigPath, []byte(file.String()), 0o600))
	link := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.Symlink(in.ConfigPath, link))

	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			assert.NoError(t, mcp.SetApproval(in.ConfigPath, "docs", fmt.Sprintf("t%d", i), mcp.ApprovalApprove))
		})
		wg.Go(func() {
			assert.NoError(t, mcp.AddServer(in.ConfigPath, fmt.Sprintf("new%d", i), mcp.ServerConfig{Command: "new"}))
		})
		wg.Go(func() {
			ok, err := mcp.RemoveServer(in.ConfigPath, fmt.Sprintf("old%d", i))
			assert.NoError(t, err)
			assert.True(t, ok)
		})
		wg.Go(func() {
			assert.ErrorContains(t, app.SaveSetting(t.Context(), in, "fast", true), "not saved: ")
		})
	}
	for key, value := range map[string]any{"effort": "high", "auto_compact_percent": 80, "tui.mouse": false} {
		wg.Go(func() { assert.NoError(t, app.SaveSetting(t.Context(), in, key, value)) })
	}
	wg.Go(func() {
		_, err := config.AddNewSettings(link, "main", false)
		assert.NoError(t, err)
	})
	wg.Wait()

	cfg, _, err := config.Load(in.ConfigPath, in.Workspace)
	require.NoError(t, err)
	assert.Len(t, cfg.MCPServers["docs"].Tools, n, "every approval")
	assert.Len(t, cfg.MCPServers, 1+n, "docs and the new servers, no old one")
	assert.Equal(t, "high", cfg.Effort)
	require.NotNil(t, cfg.AutoCompactPercent)
	assert.Equal(t, 80, *cfg.AutoCompactPercent)
	require.NotNil(t, cfg.TUI.Mouse)
	assert.False(t, *cfg.TUI.Mouse)
	assert.False(t, cfg.Fast, "undone")
	missing, err := config.AddNewSettings(in.ConfigPath, "main", true)
	require.NoError(t, err)
	assert.Empty(t, missing, "every block uah config update added")
}
