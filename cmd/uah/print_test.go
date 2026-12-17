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
)

// TestPrinter_Agents prints a subagent's state, and its tool calls with
// --verbose.
func TestPrinter_Agents(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newPrinter(&out, true)
	p.print(engine.AgentUpdated{ID: "a1", Nickname: "Ada", State: engine.AgentRunning})
	p.print(engine.AgentActivity{ID: "a1", Event: core.ToolFinished{Name: "Bash", Label: "ls", OK: true, Detail: "exit 0", Duration: time.Second}})

	assert.Contains(t, out.String(), "agent Ada: running")
	assert.Contains(t, out.String(), "agent Ada: Bash  ls (exit 0, 1.0s)")
	p.print(engine.AgentUpdated{ID: "a1", Nickname: "Ada", State: engine.AgentErrored, Message: "The 'gpt-luna-6' model is not supported"})
	assert.Contains(t, out.String(), "agent Ada: failed: The 'gpt-luna-6' model is not supported")

	out.Reset()
	quiet := newPrinter(&out, false)
	quiet.print(engine.AgentActivity{ID: "a1", Event: core.ToolFinished{Name: "Bash"}})
	assert.Empty(t, out.String())
}

// TestPrinter_Shells prints a background shell's start and end.
func TestPrinter_Shells(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newPrinter(&out, false)
	p.print(engine.ShellUpdated{ID: "shell-1", Command: "make  build", State: engine.ShellRunning, Log: "/tmp/shell-1.log"})
	p.print(engine.ShellUpdated{ID: "shell-1", State: engine.ShellExited, ExitCode: 2})
	p.print(engine.ShellUpdated{ID: "shell-2", State: engine.ShellKilled})

	assert.Contains(t, out.String(), "shell shell-1: started: make build (log /tmp/shell-1.log)")
	assert.Contains(t, out.String(), "shell shell-1: exited 2")
	assert.Contains(t, out.String(), "shell shell-2: stopped")
}

// TestPrinter_ToolBridge prints a script's call of a session tool.
func TestPrinter_ToolBridge(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	p := newPrinter(&out, false)
	p.print(engine.ToolBridgeCalled{Name: "mcp__docs__search", OK: true, Duration: 1500 * time.Millisecond})
	p.print(engine.ToolBridgeCalled{Name: "mcp__docs__get", Error: "denied"})
	assert.Contains(t, out.String(), "uah tool: mcp__docs__search (ok, 1.5s)")
	assert.Contains(t, out.String(), "uah tool: mcp__docs__get failed: denied")
}

// TestPrinter_EffortUpdatesOff warns on stderr when the backend rejects
// effort updates.
func TestPrinter_EffortUpdatesOff(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	newPrinter(&out, false).print(engine.EffortUpdatesOff{Err: "rejected"})

	assert.Contains(t, out.String(), "warning: effort updates were rejected by the backend; switching effort per request (cache misses on switches)")
}

// TestPrinter_InputTransformed warns on stderr when the provider removed
// items from the request, and --json gives the counts.
func TestPrinter_InputTransformed(t *testing.T) {
	t.Parallel()
	e := engine.InputTransformed{Model: "gpt-6.2-astra", Removed: 2, Changes: []engine.InputChange{{Type: "reasoning", Action: "removed", Reason: "prefix_mismatch", Count: 2}}}
	var out bytes.Buffer
	newPrinter(&out, false).print(e)
	assert.Contains(t, out.String(), "warning: the provider changed the request before the model read it: 2 reasoning removed (prefix_mismatch)")

	dto, ok := sessionEventDTO(e)
	require.True(t, ok)
	b, err := json.Marshal(dto)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"type":"input_transformed"`)
	assert.Contains(t, string(b), `"model":"gpt-6.2-astra","removed":2,"changes":[{"type":"reasoning","action":"removed","reason":"prefix_mismatch","count":2}]`)
}
