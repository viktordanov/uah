package embedded

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

func TestMCPExplicitServerName(t *testing.T) {
	t.Parallel()

	servers := []string{"team", "team/docs", "team:docs", "team+docs", "internal@", "dots.", "_team_", "team=docs", "team docs", "team[api]", "team–docs"}
	for _, tc := range []struct{ prompt, want string }{
		{"use team/docs", "team/docs"},
		{"Use “team”", "team"},
		{"Use “team–docs”", "team–docs"},
		{"Call «mcp__team__echo».", "team"},
		{"Call 「mcp__team__echo」。", "team"},
		{"Use team…", "team"},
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
	t.Parallel()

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
	t.Parallel()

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
		{"skip injected", []core.UserInput{{ID: session.InjectedIDPrefix + "job", Text: "use other"}, {Text: "docs"}}, []string{"docs"}},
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

func TestMCPWildcardShortenedPrefixes(t *testing.T) {
	t.Parallel()

	// At 56 bytes the server plus a one-byte tool still fits. Above
	// that boundary every name loses its tail before the hash.
	for _, length := range []int{55, 56, 57, 78} {
		stem := strings.Repeat("x", length-1)
		server := stem + "a"
		for _, other := range []string{stem + "b", "separate"} {
			s := mcpSelection{
				mcpPolicy: newMCPPolicy(toolpolicy.Policy{}, []string{server, other}, nil),
				scope:     newScope(engine.Scope{Tools: []string{"mcp__" + server + "__*"}}),
			}
			eligible := other == "separate" || length <= 56
			visible, named := s.server(server, true)
			assert.Equal(t, eligible, visible, "%d vs %s", length, other)
			assert.Equal(t, eligible, named)
			assert.Equal(t, eligible, s.allows(mcpCandidate(server, "x")))
		}
	}
}
