package embedded

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/patch"
	"github.com/viktordanov/uah/internal/rules"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

var _ engine.Scoper = (*Engine)(nil)

// builtinTools are the tools a scope can leave out through the request's
// disallowed tools, with the goal tools and the subagent tools (see
// disallow); MCP tools are filtered by name.
var builtinTools = slices.Concat([]string{tool.BashName, tool.ViewImageName, tool.SkillUseName, patch.ToolName, engine.QuestionToolName, toolWaitShell, toolKillShell, toolAdvisor, toolSearchName, mcp.ComputerTool}, goal.ToolNames)

// SetScope narrows a session's tools and pre-approves some of its actions
// from its next run (engine.Scoper).
func (e *Engine) SetScope(sessionID string, s engine.Scope) {
	if s.Tools == nil && len(s.Approve) == 0 && !s.NeverAsk && s.CommandTimeout == 0 && !s.NoTools {
		e.scopes.Delete(sessionID)

		return
	}
	e.scopes.Store(sessionID, newScope(s))
}

// scope is the session's scope, nil when it has none.
func (e *Engine) scope(sessionID string) *scope {
	v, _ := e.scopes.Load(sessionID)
	s, _ := v.(*scope)

	return s
}

// scope is an engine.Scope ready to apply: the pre-approved commands as
// allow rules.
type scope struct {
	engine.Scope

	commands *rules.Policy
}

func newScope(s engine.Scope) *scope {
	var prefixes []string
	for _, a := range s.Approve {
		if !strings.HasPrefix(a, mcp.Prefix) {
			prefixes = append(prefixes, a)
		}
	}
	var allow []rules.Rule
	for _, p := range prefixes { // one at a time, so a bad prefix drops only itself
		if r, err := rules.FromPrefixes([]string{p}, rules.Allow, "agent"); err == nil {
			allow = append(allow, r...)
		}
	}

	return &scope{Scope: s, commands: rules.New(allow...)}
}

// offers reports whether the scope offers the tool.
func (s *scope) offers(name string) bool {
	return s == nil || s.Tools == nil || toolpolicy.Match(s.Tools, name, "")
}

// disallow adds the built-in tools and the subagent tools (agents, which
// only the subagents name) the scope does not offer to the request's
// disallowed tools. A role's tool list never names a goal or subagent
// tool, so a scoped child is not offered them. An unscoped child is, for
// its parent's prompt cache, and their calls are refused.
func (s *scope) disallow(disallowed, agents []string) []string {
	for _, name := range slices.Concat(builtinTools, agents) {
		if !s.offers(name) && !slices.Contains(disallowed, name) {
			disallowed = append(disallowed, name)
		}
	}

	return disallowed
}

// disallowResources adds the MCP resource tools the scope does not offer
// to the request's disallowed tools.
func (s *scope) disallowResources(disallowed []string) []string {
	for _, name := range []string{mcp.ListResourcesTool, mcp.ListResourceTemplatesTool, mcp.ReadResourceTool} {
		if !s.offers(name) && !slices.Contains(disallowed, name) {
			disallowed = append(disallowed, name)
		}
	}

	return disallowed
}

// closed reports whether the scope offers no tool now (Scope.NoTools).
func (s *scope) closed() bool { return s != nil && s.NoTools }

// closedRegistry offers no tool and refuses every call; a past call's
// result still reads through its own tool (Scope.NoTools).
type closedRegistry struct{ tool.Registry }

func (closedRegistry) StaticDefinitions() []tool.Definition { return nil }

func (closedRegistry) Skills() []tool.Skill { return nil }

func (r closedRegistry) Resolve(name string) (tool.Translator, bool) {
	t, ok := r.Registry.Resolve(name)
	if !ok {
		return t, ok
	}

	return policyRefusal{Translator: t, name: name, why: "this session offers no tools now; answer instead"}, true
}

// commandTimeout is the limit on each command, 0 for none.
func (s *scope) commandTimeout() time.Duration {
	if s == nil {
		return 0
	}

	return s.CommandTimeout
}

// mcpTools are the MCP tools the scope offers.
func (s *scope) mcpTools(tools []mcp.Tool, policy mcpPolicy) []mcp.Tool {
	if s == nil || s.Tools == nil {
		return tools
	}

	return slices.DeleteFunc(slices.Clone(tools), func(t mcp.Tool) bool {
		return !policy.uniqueServer(t) || !toolpolicy.Match(s.Tools, t.Name, t.Server)
	})
}

// mcpApprovals binds role approvals to this run's raw identities. A
// pending server can still own the plain name of a collision, so compare
// against all configured servers before approving a model or bridge call.
func (s *scope) mcpApprovals(policy mcpPolicy, tools []mcp.Tool) map[[2]string]bool {
	if s == nil || len(s.Approve) == 0 {
		return nil
	}
	owners := map[string][2]string{}
	for _, t := range tools {
		name := mcpCandidate(t.Server, t.Tool).Name
		if _, seen := owners[name]; seen {
			owners[name] = [2]string{} // both sides need approval
		} else {
			owners[name] = [2]string{t.Server, t.Tool}
		}
	}
	approved := map[[2]string]bool{}
	for _, t := range tools {
		id := [2]string{t.Server, t.Tool}
		if owners[t.Name] == id && toolpolicy.Match(s.Approve, t.Name, t.Server) && policy.uniqueServer(t) {
			approved[id] = true
		}
	}

	return approved
}

// A delimiter inside a longer server name can also overlap a shorter
// server's tool. A shortened name may not contain the whole server name.
func (p mcpPolicy) uniqueServer(t mcp.Tool) bool {
	server := mcp.Sanitize(t.Server)
	if p.shared[server] {
		return false
	}
	for name := range p.shared {
		if name != server && (strings.HasPrefix(t.Name, mcp.Prefix+name+"__") || mcp.ShortenedServer(t.Name, name)) {
			return false
		}
	}

	return true
}

// approves reports whether a command or a patch is approved in advance:
// each of its simple commands starts with an approved prefix. The
// prefixes are the approver's kind of prefix rule, matched the same way,
// but they answer the prompt rather than allow: an allow rule runs a
// command outside the sandbox, and a scope never widens the mode.
func (s *scope) approves(p approval.Prompt) bool {
	if p.MCPTool != "" {
		return false // the MCP gate applies the scope before it asks
	}
	commands, ok := rules.Split(p.Command)
	if !ok {
		return false
	}
	r, matched := s.commands.Check(commands)

	return matched && r.Decision == rules.Allow
}

// ask answers what the scope approves in advance and passes the rest on.
// An escalation in read only mode is still asked, so read only stays read
// only. The rules and the approval policy decide before any ask, so a
// forbid rule and the policy never still hold.
func (s *scope) ask(next approval.Ask, mode func() approval.Mode) approval.Ask {
	return func(ctx context.Context, p approval.Prompt) approval.Answer {
		if s.approves(p) && (!p.Escalation || mode() != approval.ModeReadOnly) {
			return approval.Approve
		}
		if next == nil {
			return approval.DeclineBecause("no user can approve it in this headless run.")
		}

		return next(ctx, p)
	}
}

// neverAsk declines what would ask: the scope's session has no one to
// approve anything (engine.Scope.NeverAsk).
func neverAsk(context.Context, approval.Prompt) approval.Answer {
	return approval.DeclineBecause("this session never asks for approval; stay within the sandbox.")
}
