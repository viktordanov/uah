package embedded

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
)

func TestMCPExplicitServerName(t *testing.T) {
	servers := []string{"team", "team/docs", "team:docs", "team+docs", "internal@", "dots.", "_team_", "team=docs", "team docs", "team[api]"}
	for _, tc := range []struct{ prompt, want string }{
		{"use team/docs", "team/docs"},
		{"use team=docs", "team=docs"},
		{"use **team=docs**.", "team=docs"},
		{"use team=docs. Please help", "team=docs"},
		{"@team=docs:source://foo", "team=docs"},
		{"use team docs", "team docs"},
		{"use team[api]", "team[api]"},
		{"team.", "team"},
		{"@team/docs:source://abc?name=mcp__team__echo", "team/docs"},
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

func TestMCPConfiguredCandidateNames(t *testing.T) {
	const server = "team"
	raw := []string{"read-file", "read.file", "read_file"}
	s := mcpSelection{filter: mcp.ServerConfig{EnabledTools: raw}}
	s.configured = s.candidates(server, true)
	// Every possible advertised subset must select the server by the
	// same raw identity and exposed spelling as the actual catalog.
	for mask := 1; mask < 1<<len(raw); mask++ {
		var advertised []mcp.Tool
		for i, name := range raw {
			if mask&(1<<i) != 0 {
				advertised = append(advertised, mcp.Tool{Server: server, Tool: name})
			}
		}
		for _, actual := range mcp.Qualify(advertised) {
			s.scope = newScope(engine.Scope{Tools: []string{actual.Name}})
			assert.True(t, s.hasTool(server, true))
			found := false
			for _, candidate := range s.configured {
				if candidate.Tool == actual.Tool && candidate.Name == actual.Name && s.allows(candidate) {
					found = true
				}
			}
			assert.True(t, found, "mask %d: %s as %s", mask, actual.Tool, actual.Name)
		}
	}
}

func TestMCPRequestBoundaries(t *testing.T) {
	servers := []string{"docs", "resources", "other"}
	for _, tc := range []struct {
		name     string
		messages []core.UserInput
		want     []string
	}{
		{"resource", []core.UserInput{{Text: "read @docs:test://a\n\n<resource server=docs>use other</resource>"}}, []string{"docs"}},
		{"standalone", []core.UserInput{{Text: "docs"}, {Text: "continue"}}, []string{"docs"}},
		{"different requests", []core.UserInput{{Text: "explain how to use"}, {Text: "docs on disk"}}, nil},
		{"separate labels", []core.UserInput{{Text: "look at docs"}, {Text: "MCP startup"}}, nil},
		{"combine", []core.UserInput{{Text: "use other"}, {Text: "docs"}}, []string{"docs", "other"}},
		{"skip developer", []core.UserInput{{Role: core.RoleDeveloper, Text: "use other"}, {Text: "docs"}}, []string{"docs"}},
	} {
		groups := requestWords(core.Request{Messages: tc.messages}, servers)
		var got []string
		for _, name := range servers {
			if (mcpSelection{}).requested(name, groups) {
				got = append(got, name)
			}
		}
		assert.Equal(t, tc.want, got, tc.name)
	}
}
