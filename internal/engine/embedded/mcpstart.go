package embedded

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/viktordanov/uagent/core"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

// mcpSelection decides which connections this run needs before starting
// any of them. The full policy still checks each actual tool by identity
// after discovery. A reviewer that offers only Bash and ViewImage never
// waits for a server, even a required one.
type mcpSelection struct {
	mcpPolicy

	filter     mcp.ServerConfig // only enabled_tools and disabled_tools
	scope      *scope
	disallowed []string
	resources  bool
}

func (w *wiring) selectMCP(scope *scope, disallowed []string, req core.Request) (mcpPolicy, map[string]bool) {
	var names []string
	if w.e.cfg.MCP != nil && !scope.closed() {
		names = w.e.cfg.MCP.Names()
	}
	mp := newMCPPolicy(w.e.cfg.Tools, names, nil)
	if len(names) == 0 {
		return mp, nil
	}
	s := mcpSelection{
		mcpPolicy: mp, scope: scope, disallowed: disallowed,
		resources: len(bridgeResources(true, scope.disallowResources(slices.Clip(disallowed)))) != 0,
	}
	want := map[string]bool{}
	words := requestWords(req)
	for _, name := range names {
		s.filter.EnabledTools, s.filter.DisabledTools = w.e.cfg.MCP.ToolFilters(name)
		if visible, named := s.server(name); visible {
			want[name] = named || s.requested(name, words)
		}
	}

	return mp, want
}

// server reports whether any tool or resource can be offered, and
// whether a role or an explicit allowlist selected this server by name.
func (s mcpSelection) server(server string) (visible, named bool) {
	scoped := s.scope != nil && s.scope.Tools != nil
	if (s.policy.Restricted() || scoped) && s.shared[mcp.Sanitize(server)] {
		return false, false
	}
	whole := s.policy.AllowsServer(server)
	if s.hasTool(server, whole, scoped) {
		return true, scoped || s.policy.Allow != nil
	}

	return whole && s.resources, whole && s.policy.Allow != nil
}

// hasTool checks configured raw tool names first. Without a configured
// list, a server pattern or a permitted individual name can match.
func (s mcpSelection) hasTool(server string, whole, scoped bool) bool {
	if s.filter.EnabledTools != nil {
		return slices.ContainsFunc(s.filter.EnabledTools, func(raw string) bool { return s.allows(server, raw) })
	}
	prefix := mcp.Prefix + mcp.Sanitize(server) + "__"
	if whole && (!scoped || toolpolicy.Match(s.scope.Tools, prefix+"*", server)) {
		return true
	}
	// The policy names raw tools. The role and the request disallow
	// list use their exposed names.
	entries := s.policy.Allow
	if whole && scoped {
		entries = s.scope.Tools
	}
	for _, entry := range entries {
		if raw, ok := strings.CutPrefix(entry, prefix); ok && raw != "*" && s.allows(server, raw) {
			return true
		}
	}

	return false
}

func (s mcpSelection) allows(server, raw string) bool {
	name := exposed(mcp.Tool{Server: server, Tool: raw})

	return s.filter.Allows(raw) && s.policy.AllowsMCP(server, raw) && !slices.Contains(s.disallowed, name) &&
		(s.scope == nil || s.scope.Tools == nil || toolpolicy.Match(s.scope.Tools, name, server))
}

// requestWords reads only this submission, without developer instructions
// or text a resource server attached to it. Keep punctuation in server
// names and split "@server:uri" at the colon.
func requestWords(req core.Request) []string {
	var words []string
	add := func(text string) {
		for _, word := range strings.FieldsFunc(mcp.WithoutResources(text), func(c rune) bool {
			return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("@_.-", c)
		}) {
			words = append(words, strings.TrimSuffix(word, "."))
		}
	}
	if len(req.Messages) == 0 {
		add(req.Prompt)
	}
	for _, msg := range req.Messages {
		if msg.Role != core.RoleDeveloper {
			add(msg.Text)
		}
	}

	return words
}

// requested recognizes qualified tool and server names, @mentions and
// "use <server>" or "<server> MCP" in a prompt. An unrelated substring
// of a longer name never waits for a different server.
func (s mcpSelection) requested(server string, words []string) bool {
	name := mcp.Prefix + mcp.Sanitize(server)
	for i, word := range words {
		switch {
		case word == name || word == name+"__" || word == "@"+server:
			return true
		case word == server && namesServer(words, i):
			return true
		case strings.HasPrefix(word, name+"__"):
			raw := strings.TrimPrefix(word, name+"__")
			if s.allows(server, raw) || slices.ContainsFunc(s.filter.EnabledTools, func(tool string) bool {
				return mcp.Sanitize(tool) == raw && s.allows(server, tool)
			}) {
				return true
			}
		}
	}

	return false
}

func namesServer(words []string, i int) bool {
	label := func(word string) bool { return strings.EqualFold(word, "server") || strings.EqualFold(word, "mcp") }

	return len(words) == 1 || i > 0 && (strings.EqualFold(words[i-1], "use") || label(words[i-1])) ||
		i+1 < len(words) && label(words[i+1])
}

// mcpCatalog takes one snapshot for the model and the bridge. A notice
// goes to the same event stream as the rest of the session's status.
func (w *wiring) mcpCatalog(ctx context.Context, scope *scope, req core.Request) (mcp.Catalog, mcpPolicy, error) {
	mp, want := w.selectMCP(scope, req.DisallowedTools, req)
	mp.warn = func(msg string) { _, _ = fmt.Fprintf(w.l.Stderr, "mcp> %s\n", msg) }
	if len(want) == 0 {
		return mcp.Catalog{}, mp, nil
	}
	catalog, err := w.e.cfg.MCP.RunCatalog(ctx, want)
	if err != nil {
		return mcp.Catalog{}, mp, fmt.Errorf("failed to start MCP servers: %w", err)
	}
	for _, err := range catalog.Failures {
		mp.warn(err.Error())
	}
	if len(catalog.Pending) != 0 && w.emit != nil {
		w.emit(session.Notice{
			At: time.Now(), Level: session.LevelInfo,
			Message: "MCP tools are still pending for " + strings.Join(catalog.Pending, ", ") + ". The next run will include them if ready.",
		})
	}

	return catalog, mp, nil
}
