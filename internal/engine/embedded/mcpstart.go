package embedded

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/run/core"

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
	configured []mcp.Tool       // nil when only discovery can supply the raw names
	scope      *scope
	disallowed []string
	resources  bool
}

// The bridge preflight selects silently. Only the run's catalog reports exclusions.
func (w *wiring) selectMCP(scope *scope, req core.Request, warn func(string)) (mcpPolicy, map[string]bool) {
	var names []string
	if w.e.cfg.MCP != nil && !scope.closed() {
		names = w.e.cfg.MCP.Names()
	}
	mp := newMCPPolicy(w.e.cfg.Tools, names, warn)
	if len(names) == 0 {
		return mp, nil
	}
	disallowed := req.DisallowedTools
	s := mcpSelection{
		mcpPolicy: mp, scope: scope, disallowed: disallowed,
		resources: len(bridgeResources(true, scope.disallowResources(slices.Clip(disallowed)))) != 0,
	}
	want := map[string]bool{}
	words := requestWords(req, names)
	for _, name := range names {
		s.filter.EnabledTools, s.filter.DisabledTools = w.e.cfg.MCP.ToolFilters(name)
		whole := s.policy.AllowsServer(name)
		s.configured = s.candidates(name, whole)
		if visible, named := s.server(name, whole); visible {
			want[name] = named || s.requested(name, words)
		}
	}

	return mp, want
}

// An enabled_tools list or a policy naming individual tools gives us
// raw identities. An unrestricted server without such a list is open.
func (s mcpSelection) candidates(server string, whole bool) []mcp.Tool {
	names := s.filter.EnabledTools
	if names == nil && whole {
		return nil
	}
	if names == nil {
		prefix := mcp.Prefix + mcp.Sanitize(server) + "__"
		for _, entry := range s.policy.Allow {
			if raw, ok := strings.CutPrefix(entry, prefix); ok && raw != "*" {
				names = append(names, raw)
			}
		}
	}
	tools := make([]mcp.Tool, 0, len(names))
	for _, raw := range names {
		if !slices.Contains(s.filter.DisabledTools, raw) {
			tools = append(tools, mcp.Tool{Server: server, Tool: raw})
		}
	}
	// Each enabled raw name may be the only one actually advertised.
	// Retain the plain form for every possible owner, plus possible
	// suffixed names. Only discovery decides which names to expose.
	var aliases []mcp.Tool
	if !s.policy.Restricted() && len(tools) > 1 {
		for _, t := range mcp.Qualify(slices.Clone(tools)) {
			if t.Name != mcpCandidate(server, t.Tool).Name {
				aliases = append(aliases, t)
			}
		}
	}
	for i, t := range tools {
		tools[i] = mcpCandidate(server, t.Tool)
	}

	return append(tools, aliases...)
}

// server reports whether any tool or resource can be offered, and
// whether a role or an explicit allowlist selected this server by name.
func (s mcpSelection) server(server string, whole bool) (visible, named bool) {
	scoped := s.scope != nil && s.scope.Tools != nil
	hasTool := s.hasTool(server, scoped)
	resources := whole && s.resources
	if !hasTool && !resources {
		s.reportExcluded()

		return false, false
	}
	if (s.policy.Restricted() || scoped) && s.shared[mcp.Sanitize(server)] {
		// Resource arguments name the raw server, even if a role cannot
		// safely identify any qualified tool from this server.
		if !s.policy.Restricted() {
			return resources, false
		}
		if s.warn != nil {
			s.warn(fmt.Sprintf("tool policy: left out %s%s__* (server %q): %s", mcp.Prefix, mcp.Sanitize(server), server, ambiguousMCPServer))
		}

		return false, false
	}

	return true, hasTool && (scoped || s.approvalNames(server)) || s.policy.Allow != nil
}

// An approval is an explicit reference only for an eligible tool. It
// never grants a server access or preapproves an ambiguous name.
func (s mcpSelection) approvalNames(server string) bool {
	if s.scope == nil || len(s.scope.Approve) == 0 || s.shared[mcp.Sanitize(server)] {
		return false
	}
	prefix := mcp.Prefix + mcp.Sanitize(server) + "__"

	return toolpolicy.Match(s.scope.Approve, prefix+"*", server) ||
		slices.ContainsFunc(s.scope.Approve, func(entry string) bool {
			return strings.HasPrefix(entry, mcp.Prefix) && s.requestedTool(server, prefix, entry)
		})
}

// If the server can start, discovery reports its own exclusions instead.
func (s mcpSelection) reportExcluded() {
	if s.warn == nil || !s.policy.Restricted() {
		return
	}
	for _, t := range s.configured {
		if !s.inScope(t) {
			continue
		}
		switch {
		case !s.uniqueServer(t):
			s.leftOut(t, ambiguousMCPServer)
		case t.Name != exposed(t):
			s.leftOut(t, shortenedMCPTool)
		}
	}
}

func (s mcpSelection) hasTool(server string, scoped bool) bool {
	if s.configured != nil {
		return slices.ContainsFunc(s.configured, s.allows)
	}
	prefix := mcp.Prefix + mcp.Sanitize(server) + "__"
	// Reject a prefix that *every* tool from the server would share
	// with a shorter server. Identical server names are handled in
	// server(), which also checks resource access and emits a warning.
	probe := mcp.Tool{Server: server, Name: prefix}
	if len(prefix) >= mcp.MaxNameLength {
		// Even a one-character tool is shortened. All its possible
		// names share the same retained prefix, regardless of the hash.
		if s.policy.Restricted() {
			return false
		}
		probe = mcpCandidate(server, "x")
	}
	if (scoped || s.policy.Restricted()) && !s.shared[mcp.Sanitize(server)] && !s.uniqueServer(probe) {
		return false
	}

	return !scoped || toolpolicy.Match(s.scope.Tools, prefix+"*", server) ||
		slices.ContainsFunc(s.scope.Tools, func(name string) bool { return s.requestedTool(server, prefix, name) })
}

func mcpCandidate(server, raw string) mcp.Tool {
	return mcp.Qualify([]mcp.Tool{{Server: server, Tool: raw}})[0]
}

func (s mcpSelection) allows(t mcp.Tool) bool {
	if (s.policy.Restricted() || s.scope != nil && s.scope.Tools != nil) && !s.uniqueServer(t) {
		return false
	}

	return (!s.policy.Restricted() || t.Name == exposed(t)) && s.policy.AllowsMCP(t.Server, t.Tool) && s.inScope(t)
}

func (s mcpSelection) inScope(t mcp.Tool) bool {
	return !slices.Contains(s.disallowed, t.Name) &&
		(s.scope == nil || s.scope.Tools == nil || toolpolicy.Match(s.scope.Tools, t.Name, t.Server))
}

// A role or prompt can name the exposed read_file even when the raw
// read_file is disabled. A server may offer read-file or read.file.
// With no list of raw names, leave that distinction to discovery.
func (s mcpSelection) requestedTool(server, prefix, word string) bool {
	if s.configured != nil {
		return slices.ContainsFunc(s.configured, func(t mcp.Tool) bool {
			// All possible owners of the plain name must settle. If
			// only the suffixed tool connects, it gets the plain name.
			collision := !s.policy.Restricted() && mcp.CollisionOf(word, exposed(t)) && !s.uniqueServer(t)

			return (word == t.Name || word == prefix+t.Tool || collision) && s.allows(t)
		})
	}
	if raw, ok := strings.CutPrefix(word, prefix); ok {
		t := mcpCandidate(server, raw)
		alias := word == t.Name && strings.Contains(raw, "_")

		return (alias || s.filter.Allows(raw)) && s.allows(t)
	}

	return !s.policy.Restricted() && mcp.ShortenedServer(word, server) && !slices.Contains(s.disallowed, word)
}

// mcpCatalog takes one snapshot for the model and the bridge. A notice
// goes to the same event stream as the rest of the session's status.
func (w *wiring) mcpCatalog(ctx context.Context, scope *scope, req core.Request) (mcp.Catalog, mcpPolicy, error) {
	warn := func(msg string) { _, _ = fmt.Fprintf(w.l.Stderr, "mcp> %s\n", msg) }
	mp, want := w.selectMCP(scope, req, warn)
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
