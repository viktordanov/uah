package embedded

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/toolpolicy"
)

// The remote job plan an MCP call runs as (see docs/design/mcp.md).
const (
	mcpPlanType    operation.RemoteJobPlanType    = engine.MCPPlanType
	mcpPlanVersion operation.RemoteJobPlanVersion = 1
)

// mcpPlan is the remote job's plan: which tool to call, with what, or
// with Op set, a resource request or a desktop action. A plan stored
// before Op existed is a tool call.
type mcpPlan struct {
	Server     string          `json:"server"`
	Tool       string          `json:"tool,omitempty"`
	Arguments  json.RawMessage `json:"arguments,omitempty"`
	Op         string          `json:"op,omitempty"`
	Generation uint64          `json:"generation,omitempty"`
	Cursor     string          `json:"cursor,omitempty"`
	URI        string          `json:"uri,omitempty"`
}

// mcpOutputs is what a completed call keeps in the job's handle, which the
// runner stores untruncated: its images, as data: URLs.
type mcpOutputs struct {
	Images []string `json:"images,omitempty"`
}

// mcpRegistry offers the MCP tools besides the runner's and resolves every
// mcp__ name, so a session with past MCP calls resumes even when the server
// is gone: the stored results need no server.
type mcpRegistry struct {
	tool.Registry

	computer *mcp.Computer

	tools  runTools
	search *toolSearch
	// resources offers Codex's resource tools.
	resources []tool.Definition
	gate      mcpGate
}

// mcpGate asks the user about calls whose approval_mode needs it, through
// the same prompt as sandbox escalations.
type mcpGate struct {
	// ctx bounds the approval of a call decided in Translate.
	ctx   context.Context
	ask   approval.Ask // nil: no one can answer (headless)
	never bool         // approval_policy "never"
	// m, when set, has the tools' live approval modes and saves "don't ask
	// again for this tool"; warn reports a save that failed.
	m    *mcp.Manager
	warn func(string)
	// changes, set with m, wakes the run's other open prompts when "don't
	// ask again" allows a tool, so those for the same tool stop asking.
	changes *approval.Changes
	// approved, when set, reports the tools the session's scope approved
	// in advance: they run as with approval_mode approve.
	approved map[[2]string]bool // raw server and tool, fixed for the run
	// yolo, when set, reports yolo mode, where every tool runs unasked.
	yolo func() bool
	// servers, when set, reports the servers the resource tools may reach
	// (the tool policy's, toolpolicy.Policy.AllowsServer); nil: every one.
	servers func(server string) bool
}

// withMCP adds this run's tools and resource requests.
func withMCP(r tool.Registry, run mcpRun, gate mcpGate) tool.Registry {
	var defs []tool.Definition
	if len(run.resources) > 0 {
		defs = slices.DeleteFunc(resourceTools(), func(d tool.Definition) bool { return !slices.Contains(run.resources, d.Tool.Name) })
	}

	return mcpRegistry{Registry: r, tools: run.tools, search: run.search, resources: defs, gate: gate, computer: run.computer}
}

func (r mcpRegistry) StaticDefinitions() []tool.Definition {
	extra := len(r.resources) + len(r.tools.all)
	if r.search != nil {
		extra += 1 - r.search.count
	}
	defs := slices.Grow(r.Registry.StaticDefinitions(), extra)
	defs = append(defs, r.resources...)
	for _, t := range r.tools.all {
		if r.search == nil || !t.Deferred {
			defs = append(defs, tool.Definition{Tool: mcpDefinition(t)})
		}
	}
	if r.search != nil {
		defs = append(defs, tool.Definition{Tool: r.search.definition()})
	}
	if r.computer != nil {
		defs = append(defs, tool.Definition{Tool: mcpDefinition(mcp.ComputerDefinition())})
	}

	return defs
}

func (r mcpRegistry) Resolve(name string) (tool.Translator, bool) {
	if t, ok := r.Registry.Resolve(name); ok {
		return t, ok
	}
	if name == toolSearchName {
		// Old searches still replay when discovery is disabled.
		return searchTranslator{r.search}, true
	}
	if name == mcp.ComputerTool {
		t := mcpTranslator{name: name, computer: r.computer != nil, gate: r.gate}
		if r.computer != nil {
			// Prefetch resolves the translator before starting PreToolUse.
			// A clear during the hook must invalidate this decision too.
			t.generation = r.computer.Generation()
		}

		return t, true
	}
	if mcp.IsResourceTool(name) {
		// Offered or not, it resolves, so stored results still read.
		offered := slices.ContainsFunc(r.resources, func(d tool.Definition) bool { return d.Tool.Name == name })

		return resourceTranslator{name: name, offered: offered, servers: r.gate.servers}, true
	}
	if !strings.HasPrefix(name, mcp.Prefix) {
		return nil, false
	}
	t := r.tools.named(name)
	if t == nil {
		return mcpTranslator{name: name}, true
	}

	return mcpTranslator{name: name, tool: t, gate: r.gate}, true
}

// mcpTranslator submits an MCP call as a remote job and reads its result.
type mcpTranslator struct {
	computer   bool
	generation uint64
	name       string
	tool       *mcp.Tool // nil when no running server offers the name
	gate       mcpGate
}

func (t mcpTranslator) Translate(ctx tool.Context, call llm.ToolCall) tool.CallStatus {
	return t.decide(t.gate.ctx, call)(ctx)
}

// decide checks the arguments, and the call's approval under ctx.
func (t mcpTranslator) decide(ctx context.Context, call llm.ToolCall) submit {
	if t.tool == nil && !t.computer {
		return refuse(tool.ErrorStatus(fmt.Sprintf("tool %q is not available: no running MCP server offers it", t.name), 0))
	}
	args := bytes.TrimSpace([]byte(call.Arguments))
	if len(args) == 0 {
		args = []byte("{}")
	}
	// Checked before asking, so the user never approves a call that cannot run.
	if !json.Valid(args) || args[0] != '{' {
		return refuse(tool.ErrorStatus("the arguments must be a JSON object", 0))
	}
	if t.computer {
		// Approval is part of the serial job, immediately before dispatch.
		return submitMCP(mcpPlan{Op: mcp.ComputerTool, Arguments: args, Generation: t.generation})
	}
	if reason := t.gate.check(ctx, *t.tool, string(args)); reason != "" {
		return refuse(tool.ErrorStatus(reason, 0))
	}

	return submitMCP(mcpPlan{Server: t.tool.Server, Tool: t.tool.Tool, Arguments: args})
}

// check returns why the call may not run, or "". It blocks while the user
// decides, as a sandbox escalation does, at most until ctx ends.
func (g mcpGate) check(ctx context.Context, t mcp.Tool, args string) string {
	if g.m != nil {
		if mode, ok := g.m.ToolApproval(t); ok {
			t.Approval = mode // "don't ask again" applies at once
		}
	}
	if g.approved[[2]string{t.Server, t.Tool}] {
		t.Approval = mcp.ApprovalApprove
	}
	if !t.NeedsApproval() || g.yolo != nil && g.yolo() || hookAllowed(ctx) {
		return ""
	}
	why := fmt.Sprintf("the MCP tool %s needs the user's approval (approval_mode %q)", t.Name, t.Approval)
	if g.never {
		return "not run: " + why + ", and approval_policy is never. Tell the user what you wanted to do with it."
	}
	if g.ask == nil || ctx == nil {
		return "not run: " + why + ", and no one can approve it in this run. Tell the user what you wanted to do with it."
	}
	p := approval.Prompt{Command: t.Name + " " + args, Justification: t.Description}
	if g.m != nil {
		p.MCPTool = t.Name
	}
	answer, settled := approval.AskUnless(ctx, g.ask, p, g.changes, func() bool { return g.alwaysAllowed(t) })
	if settled {
		return ""
	}
	if answer == approval.ApproveTool && g.m != nil {
		if err := g.m.AlwaysAllow(t); err != nil && g.warn != nil {
			g.warn(err.Error())
		}
		g.changes.Notify()
	}
	if reason, ok := answer.DeclineReason(); ok {
		return "not run: " + reason
	}
	if !answer.Approved() {
		return "not run: the user declined the MCP tool " + t.Name + ". Ask the user how to proceed."
	}

	return ""
}

// alwaysAllowed reports whether "don't ask again" has allowed the tool.
func (g mcpGate) alwaysAllowed(t mcp.Tool) bool {
	if g.m == nil {
		return false
	}
	mode, ok := g.m.ToolApproval(t)

	return ok && mode == mcp.ApprovalApprove
}

// resourceTranslator submits a resource request as an MCP remote job.
type resourceTranslator struct {
	name    string
	offered bool
	servers func(string) bool
}

func (t resourceTranslator) Translate(ctx tool.Context, call llm.ToolCall) tool.CallStatus {
	if !t.offered {
		return tool.ErrorStatus(fmt.Sprintf("tool %q is not available: no MCP server is configured", t.name), 0)
	}
	plan, err := resourcePlan(t.name, call.Arguments)
	if err != nil {
		return tool.ErrorStatus(err.Error(), 0)
	}
	if t.servers != nil && (plan.Server == "" || !t.servers(plan.Server)) {
		return tool.ErrorStatus("name an MCP server that the tool policy allows as a whole (mcp__<server>__*); for this server, "+toolpolicy.Refused, 0)
	}

	return submitMCP(plan)(ctx)
}

func (t resourceTranslator) TranslateResult(callID string, status tool.CallStatus, ops []operation.Operation) (llm.ToolResult, error) {
	return mcpTranslator{name: t.name}.TranslateResult(callID, status, ops)
}

// submitMCP submits the plan as an MCP remote job.
func submitMCP(plan mcpPlan) submit {
	data, err := json.Marshal(plan)
	if err != nil {
		return refuse(tool.ErrorStatus(fmt.Sprintf("failed to encode the MCP call: %v", err), 0))
	}
	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: mcpPlanType, Version: mcpPlanVersion, Data: jsontext.Value(data)})
	if err != nil {
		return refuse(tool.ErrorStatus(fmt.Sprintf("failed to build the MCP call: %v", err), 0))
	}

	return func(tc tool.Context) tool.CallStatus {
		return tool.CallStatus{WaitingFor: []operation.ID{tc.Submit(spec)}}
	}
}

func (t mcpTranslator) TranslateResult(callID string, status tool.CallStatus, ops []operation.Operation) (llm.ToolResult, error) {
	result := llm.ToolResult{CallID: callID}
	text := func(s string) {
		result.Output = append(result.Output, llm.ToolResultOutput{Kind: llm.ToolResultText, Value: s})
	}
	if status.Error != "" {
		text("Error: " + status.Error)

		return result, nil
	}
	if len(ops) != 1 {
		return result, fmt.Errorf("MCP call %q has %d operations, want 1", callID, len(ops))
	}
	state, err := operation.DecodeRemoteJobState(ops[0])
	if err != nil {
		return result, fmt.Errorf("failed to decode MCP call %q: %w", callID, err)
	}
	switch ops[0].Status {
	case operation.StatusReady, operation.StatusAwaiting, operation.StatusCanceling:
		text("The MCP call is still running.")
	case operation.StatusFailed:
		text("Error: " + state.TerminalError)
	case operation.StatusCanceled:
		text("Error: the MCP call was canceled.")
	case operation.StatusCompleted:
		var outputs mcpOutputs
		if len(state.Handle) > 0 {
			if err := json.Unmarshal(state.Handle, &outputs); err != nil {
				return result, fmt.Errorf("failed to decode MCP call %q images: %w", callID, err)
			}
		}
		if state.TerminalResult != "" || len(outputs.Images) == 0 {
			text(state.TerminalResult)
		}
		for _, img := range outputs.Images {
			result.Output = append(result.Output, llm.ToolResultOutput{Kind: llm.ToolResultImage, Value: img})
		}
	}

	return result, nil
}
