package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/mcp"
)

// codexConfig is a Codex [mcp_servers] section, as Codex documents it.
const codexConfig = `
[mcp_servers.docs]
command = "npx"
args = ["-y", "docs-mcp"]
env = { LANG_CODE = "en" }
env_vars = ["DOCS_TOKEN"]
cwd = "/tmp"
startup_timeout_sec = 20
tool_timeout_sec = 60.5
enabled_tools = []
disabled_tools = ["delete_page"]
supports_parallel_tool_calls = true
default_tools_approval_mode = "writes"

[mcp_servers.docs.tools.search]
approval_mode = "approve"

[mcp_servers.tracker]
url = "https://mcp.example.com/mcp"
bearer_token_env_var = "TRACKER_TOKEN"
http_headers = { "X-Client" = "uah" }
env_http_headers = { "X-Team" = "TEAM" }
enabled = false
required = true
startup_timeout_ms = 1500

[mcp_servers.linear]
url = "https://mcp.linear.app/mcp"
auth = "oauth"
scopes = ["read", "write"]
oauth_resource = "https://mcp.linear.app"

[mcp_servers.linear.oauth]
client_id = "uah-client"
callback_url = "https://callback.example.com/cb"
callback_port = 8765
`

func TestMCPServers(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	user := filepath.Join(root, "config.toml")
	write(t, user, codexConfig+"\n[projects.\""+ws+"\"]\ntrusted = true\n")
	write(t, config.ProjectFile(ws), "[mcp_servers.tracker]\ncommand = \"tracker-mcp\"\n[mcp_servers.local]\ncommand = \"local-mcp\"\n")

	cfg, _, err := config.Load(user, ws)
	require.NoError(t, err)
	docs := cfg.MCPServers["docs"]
	require.NoError(t, docs.Validate())
	assert.Equal(t, []string{"-y", "docs-mcp"}, docs.Args)
	assert.NotNil(t, docs.EnabledTools, "an empty enabled_tools allows no tools")
	assert.False(t, docs.Allows("search"))
	assert.Equal(t, mcp.ApprovalApprove, docs.ApprovalFor("search"))
	assert.Equal(t, mcp.ApprovalWrites, docs.ApprovalFor("other"))
	assert.Equal(t, "tracker-mcp", cfg.MCPServers["tracker"].Command, "a project server replaces the user's whole")
	assert.Empty(t, cfg.MCPServers["tracker"].URL)
	assert.Equal(t, "local-mcp", cfg.MCPServers["local"].Command)

	user2 := filepath.Join(root, "user2.toml")
	write(t, user2, codexConfig)
	cfg, _, err = config.Load(user2, ws)
	require.NoError(t, err)
	tracker := cfg.MCPServers["tracker"]
	require.NoError(t, tracker.Validate())
	assert.False(t, tracker.IsEnabled())
	assert.Equal(t, "TEAM", tracker.EnvHTTPHeaders["X-Team"])

	linear := cfg.MCPServers["linear"]
	require.NoError(t, linear.Validate())
	assert.Equal(t, []string{"read", "write"}, linear.Scopes)
	assert.Equal(t, "uah-client", linear.OAuth.ClientID)
	assert.Equal(t, 8765, *linear.OAuth.CallbackPort)

	write(t, user2, "[mcp_servers.x]\nurl = \"https://x\"\nhttp_headers_helper = \"h\"\n")
	_, _, err = config.Load(user2, ws)
	require.ErrorContains(t, err, "unknown key", "unsupported Codex keys are errors, not ignored")

	write(t, user2, "mcp_oauth_credentials_store = \"file\"\nmcp_oauth_callback_port = 5555\nmcp_oauth_callback_url = \"http://localhost:5555/cb\"\n")
	cfg, _, err = config.Load(user2, ws)
	require.NoError(t, err)
	assert.Equal(t, "file", cfg.MCPOAuthCredentialsStore)
	assert.Equal(t, 5555, cfg.MCPOAuthCallbackPort)
}

func TestToolSearchLayerReplacesList(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	file := filepath.Join(root, "config.toml")
	write(t, file, "[tool_search]\ndefer_servers = [\"docs\", \"tracker\"]\n[projects.\""+ws+"\"]\ntrusted = true\n")
	cfg, _, err := config.Load(file, ws)
	require.NoError(t, err)
	assert.Equal(t, []string{"docs", "tracker"}, cfg.ToolSearch.DeferServers)
	write(t, config.ProjectFile(ws), "[tool_search]\ndefer_servers = []\n")
	cfg, _, err = config.Load(file, ws)
	require.NoError(t, err)
	assert.Empty(t, cfg.ToolSearch.DeferServers)
}
