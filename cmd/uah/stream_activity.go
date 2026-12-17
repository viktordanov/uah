package main

import (
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

// activityDTO reports progress of work outside the main turn. Explicit
// fields keep child prompts, tool arguments, hook commands and output paths
// out of these events, even as the in-process events gain more detail.
func activityDTO(event core.Event) (any, bool) {
	switch e := event.(type) {
	case session.HookRan:
		return struct {
			sessionHeader

			Event      string `json:"event"`
			Source     string `json:"source"`
			Outcome    string `json:"outcome"`
			DurationMS int64  `json:"duration_ms"`
		}{header("hook_ran", e.At), e.Event, e.Source, e.Outcome, e.Duration.Milliseconds()}, true
	case engine.AgentUpdated:
		return struct {
			sessionHeader

			ID       string `json:"agent_id"`
			CallID   string `json:"call_id,omitempty"`
			Nickname string `json:"nickname,omitempty"`
			Role     string `json:"role,omitempty"`
			State    string `json:"state"`
			Model    string `json:"model,omitempty"`
			Effort   string `json:"effort,omitempty"`
			Forked   bool   `json:"forked,omitempty"`
		}{header("agent_updated", e.At), e.ID, e.CallID, e.Nickname, e.Role, e.State, e.Model, e.Effort, e.Forked}, true
	case engine.AgentActivity:
		return agentToolDTO(e)
	case engine.ToolBridgeCalled:
		return struct {
			sessionHeader

			Name       string `json:"name"`
			OK         bool   `json:"ok"`
			DurationMS int64  `json:"duration_ms"`
		}{header("tool_bridge_called", e.At), e.Name, e.OK, e.Duration.Milliseconds()}, true
	case engine.ShellUpdated:
		var exit *int
		if e.State != engine.ShellRunning {
			exit = &e.ExitCode
		}

		return struct {
			sessionHeader

			ID       string `json:"shell_id"`
			CallID   string `json:"call_id,omitempty"`
			State    string `json:"state"`
			ExitCode *int   `json:"exit_code,omitempty"`
		}{header("shell_updated", e.At), e.ID, e.CallID, e.State, exit}, true
	}

	return nil, false
}

func agentToolDTO(e engine.AgentActivity) (any, bool) {
	type tool struct {
		sessionHeader

		ID     string `json:"agent_id"`
		CallID string `json:"call_id"`
		Name   string `json:"name"`
		OpID   string `json:"op_id,omitempty"`
	}
	switch a := e.Event.(type) {
	case core.ToolCalled:
		return tool{header("agent_tool_called", e.At), e.ID, a.CallID, a.Name, ""}, true
	case core.ToolStarted:
		return tool{header("agent_tool_started", e.At), e.ID, a.CallID, a.Name, a.OpID}, true
	case core.ToolFinished:
		return struct {
			tool

			OK         bool  `json:"ok"`
			DurationMS int64 `json:"duration_ms"`
		}{tool{header("agent_tool_finished", e.At), e.ID, a.CallID, a.Name, a.OpID}, a.OK, a.Duration.Milliseconds()}, true
	}

	return nil, false
}
