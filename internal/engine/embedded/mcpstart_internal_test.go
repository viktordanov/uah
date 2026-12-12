package embedded

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uagent/core"
)

func TestMCPExplicitServerName(t *testing.T) {
	servers := []string{"team", "team/docs", "team:docs", "team+docs", "internal@", "dots.", "_team_"}
	for _, tc := range []struct{ prompt, want string }{
		{"use team/docs", "team/docs"},
		{"use **team/docs**.", "team/docs"},
		{"use _team_", "_team_"},
		{"use ***team***", "team"},
		{"Call **mcp__team__echo**", "team"},
		{"Call __mcp__team__echo__.", "team"},
		{"Call _mcp__team__echo_", "team"},
		{"Call [mcp__team__echo](url)", "team"},
		{"use **@team/docs:source://foo**", "team/docs"},
		{"Use `team/docs` please", "team/docs"},
		{"use team/docs.", "team/docs"},
		{"please use team:docs", "team:docs"},
		{"@team:docs:test://a", "team:docs"},
		{"@team/docs:source://foo", "team/docs"},
		{"@team:source://foo", "team"},
		{"use team+docs", "team+docs"},
		{"internal@ MCP", "internal@"},
		{"Server: dots.", "dots."},
		{"MCP: team.", "team"},
		{"use team/other", ""},
		{"use teammate", ""},
	} {
		words := requestWords(core.Request{Prompt: tc.prompt}, servers)
		for _, server := range servers {
			assert.Equal(t, server == tc.want, (mcpSelection{}).requested(server, words), "%q selecting %q", tc.prompt, server)
		}
	}
}
