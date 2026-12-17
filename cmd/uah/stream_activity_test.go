package main

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
)

func TestScriptActivityJSON(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		event  core.Event
		kind   string
		fields map[string]any
	}{
		{session.HookRan{Event: "Stop", Source: "user", Outcome: "blocked", Command: "private", Reason: "private", Duration: 9 * time.Millisecond}, "hook_ran", map[string]any{"event": "Stop", "outcome": "blocked", "source": "user", "duration_ms": 9.0}},
		{engine.AgentUpdated{ID: "child", CallID: "parent-call", Nickname: "Ada", State: "running", Task: "private", Message: "private"}, "agent_updated", map[string]any{"agent_id": "child", "nickname": "Ada", "state": "running", "call_id": "parent-call"}},
		{engine.AgentActivity{ID: "child", Event: core.ToolCalled{Name: "Bash", CallID: "c", Arguments: "private", Label: "private"}}, "agent_tool_called", map[string]any{"name": "Bash", "agent_id": "child", "call_id": "c"}},
		{engine.AgentActivity{ID: "child", Event: core.ToolStarted{Name: "Bash", CallID: "c", OpID: "op", OutPath: "private"}}, "agent_tool_started", map[string]any{"op_id": "op", "agent_id": "child", "call_id": "c"}},
		{engine.AgentActivity{ID: "child", Event: core.ToolFinished{Name: "Bash", CallID: "c", Detail: "private", Duration: time.Second}}, "agent_tool_finished", map[string]any{"agent_id": "child", "call_id": "c", "ok": false, "duration_ms": 1000.0}},
		{engine.ToolBridgeCalled{Name: "cat", Arguments: "private", Error: "private"}, "tool_bridge_called", map[string]any{"name": "cat", "ok": false}},
		{engine.ShellUpdated{ID: "s", State: engine.ShellExited, Command: "private", Log: "private"}, "shell_updated", map[string]any{"shell_id": "s", "state": "exited", "exit_code": 0.0}},
		{engine.EffortUpdatesOff{}, "effort_updates_off", map[string]any{"level": "warning"}},
		{engine.AutoCompactionStopped{}, "auto_compaction_stopped", map[string]any{"level": "warning"}},
		{engine.InputTransformed{}, "input_transformed", map[string]any{"level": "warning"}},
		{session.Notice{Level: session.LevelError}, "notice", map[string]any{"level": "error"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			var out bytes.Buffer
			j := newJSONLWriter(&out)
			j.write(tc.event)
			require.NoError(t, j.err)
			var got map[string]any
			require.NoError(t, json.Unmarshal(out.Bytes(), &got), out.String())
			assert.Equal(t, tc.kind, got["type"])
			assert.Equal(t, 1.0, got["v"])
			assert.NotContains(t, out.String(), "private")
			for key, v := range tc.fields {
				assert.Equal(t, v, got[key], key)
			}
		})
	}
	var out bytes.Buffer
	j := newJSONLWriter(&out)
	j.write(engine.AgentActivity{ID: "child", Event: core.AssistantMessage{Text: "private"}})
	assert.Empty(t, out.String())
	j.write(engine.ShellUpdated{State: engine.ShellRunning})
	assert.NotContains(t, out.String(), "exit_code")
}
