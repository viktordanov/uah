package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

// The tool names, Codex's v1 set.
const (
	ToolSpawn  = "spawn_agent"
	ToolSend   = "send_input"
	ToolWait   = "wait_agent"
	ToolClose  = "close_agent"
	ToolResume = "resume_agent"
	// toolWaitBefore is what uah called wait_agent before; the name still
	// resolves, so a session with past calls resumes, but it is not offered.
	toolWaitBefore = "wait"
	// toolWaitShell is the embedded engine's wait for background shells.
	toolWaitShell = "wait_shell"
)

// waitMin is wait_agent's shortest timeout; max_wait (Config.MaxWait) is
// its default and longest. Codex's are 30 s by default, 10 s to 1 h; its
// parents polled with 10 s waits.
const waitMin = time.Minute

// waitNote is a timed-out wait's note: the agents are fine, wait again.
const waitNote = "No agent finished during this wait. They are still working, and nothing is wrong: call wait_agent again to keep waiting. A message does not make an agent finish sooner."

// tool is one subagent tool: what the model is offered and how a call runs.
// A new tool is one more entry in tools.
type tool struct {
	name        string
	description func(m *Manager) string
	schema      func(m *Manager) string
	run         func(ctx context.Context, m *Manager, call engine.AgentCall) (any, error)
}

var tools = []tool{
	{ToolSpawn, func(m *Manager) string { return spawnDescription(m.cfg.Roles) }, fixed(spawnSchema), runSpawn},
	{ToolSend, fixed(sendDescription), fixed(sendSchema), runSend},
	{ToolWait, func(m *Manager) string { return waitDescription(m.cfg.MaxWait) }, func(m *Manager) string { return waitSchema(m.cfg.MaxWait) }, runWait},
	{ToolClose, fixed(closeDescription), fixed(closeSchema), runClose},
	{ToolResume, fixed(resumeDescription), fixed(resumeSchema), runResume},
}

func fixed(s string) func(*Manager) string { return func(*Manager) string { return s } }

// ToolNames are the tools' names and the names past calls may use.
func (m *Manager) ToolNames() []string { return ToolNames() }

// ToolNames are the subagent tools' names and the names past calls may use.
func ToolNames() []string {
	names := []string{toolWaitBefore}
	for _, t := range tools {
		names = append(names, t.name)
	}

	return names
}

// definitions are the tools as the engine offers them.
func (m *Manager) definitions() []engine.AgentTool {
	out := make([]engine.AgentTool, 0, len(tools))
	for _, t := range tools {
		var params map[string]any
		if err := json.Unmarshal([]byte(t.schema(m)), &params); err != nil {
			panic(fmt.Sprintf("invalid %s schema: %v", t.name, err)) // a constant
		}
		out = append(out, engine.AgentTool{Name: t.name, Description: t.description(m), Parameters: params})
	}

	return out
}

// Call runs one tool call and returns its JSON result. A child at the
// depth limit is offered every tool (Attach) and has no children: its
// calls fail. Without nesting (MaxDepth 0) no session is offered them.
func (m *Manager) Call(ctx context.Context, call engine.AgentCall) (string, error) {
	if m.atLimit(call.ParentID) {
		if call.Tool == ToolSpawn || call.Tool == ToolResume {
			return "", errDepth
		}

		return "", errNoAgents
	}
	for _, t := range tools {
		if t.name != call.Tool {
			continue
		}
		out, err := t.run(ctx, m, call)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(out)
		if wait, ok := out.(waitResult); ok && len(wait.pending) != 0 {
			switch {
			case err != nil || ctx.Err() != nil:
				m.finishWait(wait.pending, false)
				if err == nil {
					return "", fmt.Errorf("the wait stopped: %w", ctx.Err())
				}
			case call.OnDelivery != nil:
				pending := wait.pending
				call.OnDelivery(func(ok bool) { m.finishWait(pending, ok) })
			default:
				m.finishWait(wait.pending, true)
			}
		}
		if err != nil {
			return "", fmt.Errorf("failed to encode the result: %w", err)
		}

		return string(data), nil
	}

	return "", fmt.Errorf("unknown agent tool %q", call.Tool)
}

// Arguments and results of the tools.
type (
	spawnArgs struct {
		Message   string `json:"message"`
		AgentType string `json:"agent_type"`
		Model     string `json:"model"`
		Effort    string `json:"reasoning_effort"`
		// ForkContext starts the child from a copy of the parent's history.
		ForkContext bool `json:"fork_context"`
	}
	spawnResult struct {
		AgentID  string `json:"agent_id"`
		Nickname string `json:"nickname"`
	}
	sendArgs struct {
		Target    string `json:"target"`
		Message   string `json:"message"`
		Interrupt bool   `json:"interrupt"`
	}
	sendResult struct {
		SubmissionID string `json:"submission_id"`
	}
	waitArgs struct {
		Targets   []string `json:"targets"`
		TimeoutMS *float64 `json:"timeout_ms"`
	}
	waitResult struct {
		Status   map[string]Status               `json:"status"`
		Facts    map[string][]compaction.Outcome `json:"tool_facts,omitempty"`
		TimedOut bool                            `json:"timed_out"`
		Note     string                          `json:"note,omitempty"`
		pending  []*waitDelivery
	}
	closeArgs struct {
		Target string `json:"target"`
	}
	closeResult struct {
		PreviousStatus Status                          `json:"previous_status"`
		Facts          map[string][]compaction.Outcome `json:"tool_facts,omitempty"`
	}
	resumeArgs struct {
		ID string `json:"id"`
	}
	resumeResult struct {
		Status Status `json:"status"`
	}
)

func runSpawn(ctx context.Context, m *Manager, call engine.AgentCall) (any, error) {
	a, err := decode[spawnArgs](call.Args)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Message) == "" {
		return nil, errEmptyMessage
	}

	return m.spawn(ctx, call, a)
}

func runSend(_ context.Context, m *Manager, call engine.AgentCall) (any, error) {
	parentID := call.ParentID
	a, err := decode[sendArgs](call.Args)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Message) == "" {
		return nil, errEmptyMessage
	}
	id, err := m.send(parentID, a.Target, a.Message, a.Interrupt)

	return sendResult{SubmissionID: id}, err
}

func runWait(ctx context.Context, m *Manager, call engine.AgentCall) (any, error) {
	parentID := call.ParentID
	a, err := decode[waitArgs](call.Args)
	if err != nil {
		return nil, err
	}
	timeout, err := m.waitTimeout(a)
	if err != nil {
		return nil, err
	}

	return m.prepareWait(ctx, parentID, a.Targets, timeout)
}

// waitTimeout is how long a wait_agent call with these arguments waits:
// max_wait, or timeout_ms within waitMin and max_wait.
func (m *Manager) waitTimeout(a waitArgs) (time.Duration, error) {
	if len(a.Targets) == 0 {
		return 0, errors.New("agent ids must be non-empty")
	}
	if a.TimeoutMS != nil && *a.TimeoutMS <= 0 {
		return 0, errors.New("timeout_ms must be greater than zero")
	}

	return engine.WaitTimeout(a.TimeoutMS, waitMin, m.cfg.MaxWait), nil
}

// WaitTimeout is how long a wait_agent call waits (engine.Subagents).
func (m *Manager) WaitTimeout(tool string, args json.RawMessage) (time.Duration, bool) {
	if tool != ToolWait {
		return 0, false
	}
	a, err := decode[waitArgs](args)
	if err != nil {
		return 0, false
	}
	timeout, err := m.waitTimeout(a)

	return timeout, err == nil
}

// newWaitResult is wait_agent's result; a timed-out one says the agents
// are fine.
func newWaitResult(statuses map[string]Status, timedOut bool) waitResult {
	res := waitResult{TimedOut: timedOut}
	res.shareFacts(statuses)
	if timedOut {
		res.Note = waitNote
	}

	return res.fit(statuses)
}

func runClose(ctx context.Context, m *Manager, call engine.AgentCall) (any, error) {
	parentID := call.ParentID
	a, err := decode[closeArgs](call.Args)
	if err != nil {
		return nil, err
	}
	result, err := m.closeAgent(parentID, a.Target)
	if len(result.Facts) != 0 {
		m.watchCloseDelivery(ctx, call, result)
	}

	return result, err
}

func runResume(ctx context.Context, m *Manager, call engine.AgentCall) (any, error) {
	parentID := call.ParentID
	a, err := decode[resumeArgs](call.Args)
	if err != nil {
		return nil, err
	}
	status, err := m.resume(ctx, parentID, strings.TrimSpace(a.ID))

	return resumeResult{Status: status}, err
}

var errEmptyMessage = errors.New("empty message can't be sent to an agent")

// decode decodes a tool's arguments.
func decode[A any](raw json.RawMessage) (A, error) {
	var a A
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("invalid arguments: %w", err)
	}

	return a, nil
}
