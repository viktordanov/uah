package embedded

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	if (scoped || s.policy.Restricted()) && !s.shared[mcp.Sanitize(server)] &&
		!s.uniqueServer(mcp.Tool{Server: server, Name: prefix}) {
		return false
	}
	if s.policy.Restricted() && len(prefix) >= mcp.MaxNameLength {
		return false // even the shortest tool would be hashed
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

// requestWords reads only this submission, without developer instructions
// or text a resource server attached to it. Try exact configured names
// before treating punctuation inside a name as a word boundary.
func requestWords(req core.Request, servers []string) []string {
	var words []string
	add := func(text string) {
		for rest := mcp.WithoutResources(text); rest != ""; {
			if name := requestServer(rest, servers); name != "" {
				words = append(words, name)
				rest = rest[len(name):]
				if name[0] == '@' && strings.HasPrefix(rest, ":") {
					rest = afterResource(rest)
				}

				continue
			}
			end := strings.IndexFunc(rest, requestBoundary)
			if end < 0 {
				end = len(rest)
			}
			if end == 0 {
				_, n := utf8.DecodeRuneInString(rest)
				rest = rest[n:]

				continue
			}
			if word := requestWord(rest[:end], servers); word != "" {
				words = append(words, word)
			}
			rest = rest[end:]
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

func afterResource(s string) string {
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[i:]
	}
	return ""
}

func requestBoundary(c rune) bool {
	return unicode.IsSpace(c) || strings.ContainsRune("`\"'()[]{}<>,;!?=*~", c)
}

// Prefer the longest complete name. A configured "team=docs" must
// win over "team", including when used as a resource mention.
func requestServer(text string, servers []string) string {
	best := ""
	for _, name := range servers {
		if name == "" {
			continue
		}
		if strings.HasPrefix(text, "@") && !strings.HasPrefix(name, "@") {
			name = "@" + name
		}
		rest, ok := strings.CutPrefix(text, name)
		if !ok || len(name) <= len(best) {
			continue
		}
		tail := strings.TrimLeft(rest, ".:")
		after, _ := utf8.DecodeRuneInString(tail)
		if tail == "" || requestBoundary(after) || strings.HasPrefix(rest, ":") && text[0] == '@' {
			best = name
		}
	}

	return best
}

func requestWord(word string, servers []string) string {
	word = trimRequestWord(word, servers)
	if strings.HasPrefix(word, "@") {
		if mentions := mcp.Mentions(word, servers); len(mentions) != 0 {
			return "@" + mentions[0].Server
		}
	}

	return word
}

// Strip sentence punctuation and paired Markdown emphasis, without
// changing underscores or punctuation that belong to a configured name.
func trimRequestWord(word string, servers []string) string {
	for word != "" {
		if slices.Contains(servers, word) || strings.HasPrefix(word, "@") && slices.Contains(servers, word[1:]) {
			return word
		}
		if strings.HasSuffix(word, ".") || strings.HasSuffix(word, ":") {
			word = word[:len(word)-1]

			continue
		}
		if len(word) < 3 || !strings.ContainsAny(word[:1], "*_~") || word[0] != word[len(word)-1] {
			break
		}
		word = word[1 : len(word)-1]
	}

	return word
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
		case strings.HasPrefix(word, mcp.Prefix) && s.requestedTool(server, name+"__", word):
			return true
		}
	}

	return false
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

func namesServer(words []string, i int) bool {
	label := func(word string) bool { return strings.EqualFold(word, "server") || strings.EqualFold(word, "mcp") }

	return len(words) == 1 || i > 0 && (strings.EqualFold(words[i-1], "use") || label(words[i-1])) ||
		i+1 < len(words) && label(words[i+1])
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
