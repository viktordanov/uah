package embedded

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/mcp"
)

type testOperationContext struct {
	specs []operation.Spec
}

func (c *testOperationContext) Submit(spec operation.Spec) operation.ID {
	c.specs = append(c.specs, spec)

	return "wait-1"
}

// TestShellWaitTimeout: the wait's plan and the wake policy read the same
// timeout, max_wait without timeout_ms.
func TestShellWaitTimeout(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, extra string
		maxWait     time.Duration
		want        time.Duration
	}{
		{"default", ``, time.Hour, time.Hour},
		{"sooner", `,"timeout_ms":120000`, time.Hour, 2 * time.Minute},
		{"minimum", `,"timeout_ms":-1`, time.Hour, time.Second},
		{"above max_wait", `,"timeout_ms":7200000`, time.Hour, time.Hour},
		{"huge number", `,"timeout_ms":1e100`, time.Hour, time.Hour},
		{"configured max_wait", ``, 10 * time.Minute, 10 * time.Minute},
		{"max_wait below the minimum", `,"timeout_ms":1`, 500 * time.Millisecond, 500 * time.Millisecond},
	} {
		t.Run(tt.name, func(t *testing.T) {
			call := llm.ToolCall{Name: toolWaitShell, Arguments: `{"shell_ids":["shell-1"]` + tt.extra + `}`}
			ctx := &testOperationContext{}
			status := (shellTranslator{name: toolWaitShell, offered: true, maxWait: tt.maxWait}).Translate(ctx, call)
			require.Empty(t, status.Error)
			require.Len(t, ctx.specs, 1)
			op := operation.Operation{Type: ctx.specs[0].Type, Version: ctx.specs[0].Version, State: ctx.specs[0].State, MaxOutputLength: ctx.specs[0].MaxOutputLength}
			state, err := operation.DecodeRemoteJobState(op)
			require.NoError(t, err)
			var plan shellPlan
			require.NoError(t, json.Unmarshal(state.Plan.Data, &plan))
			assert.Equal(t, tt.want.Milliseconds(), plan.TimeoutMS)
			timeout, ok := shellWaitTimeout(call, tt.maxWait)
			assert.True(t, ok)
			assert.Equal(t, tt.want, timeout)
		})
	}
}

// TestShellWaitTimeoutIgnoresOtherOrInvalidCalls: a call the translator
// would refuse is not a wait.
func TestShellWaitTimeoutIgnoresOtherOrInvalidCalls(t *testing.T) {
	t.Parallel()

	for _, call := range []llm.ToolCall{
		{Name: toolKillShell, Arguments: `{"shell_ids":["shell-1"],"timeout_ms":3600000}`},
		{Name: toolWaitShell, Arguments: `{"timeout_ms":3600000}`},
		{Name: toolWaitShell, Arguments: `{"shell_ids":["shell-1"],"timeout_ms":"long"}`},
		{Name: toolWaitShell, Arguments: `not json`},
	} {
		_, ok := shellWaitTimeout(call, time.Hour)
		assert.False(t, ok, call.Arguments)
	}
}

func TestApprovedBackgroundCommand(t *testing.T) {
	t.Parallel()

	tc := &testOperationContext{}
	b := sandboxedBash{plainShell: "/bin/sh", cwd: t.TempDir()}
	call := llm.ToolCall{Arguments: `{"command":"echo one","Command":"echo two","background":true}`}
	run := b.submitCommand(call, "echo one", nil, "", true, approval.Decision{Run: approval.Unsandboxed})
	require.Empty(t, run(tc).Error)
	require.Len(t, tc.specs, 1)
	spec := tc.specs[0]
	state, err := operation.DecodeRemoteJobState(operation.Operation{Type: spec.Type, Version: spec.Version, State: spec.State, MaxOutputLength: spec.MaxOutputLength})
	require.NoError(t, err)
	var plan shellPlan
	require.NoError(t, json.Unmarshal(state.Plan.Data, &plan))
	require.Equal(t, "echo one", plan.Command)
}

// TestAmbiguousBashArguments: a Bash argument repeated in another case
// is refused before any approval or shell, sandboxed or not, so no
// reader can take the other command or background flag for the real one.
func TestAmbiguousBashArguments(t *testing.T) {
	t.Parallel()

	for _, arguments := range []string{
		`{"command":"echo one","Command":"echo two"}`,
		`{"command":"echo one","Background":true}`,
		`{"command":"echo one","background":true,"Command":"echo two"}`,
	} {
		call := llm.ToolCall{CallID: "c1", Arguments: arguments}
		tc := &testOperationContext{}
		status := sandboxedBash{plainShell: "/bin/sh", cwd: t.TempDir()}.decide(context.Background(), call)(tc)
		assert.Contains(t, status.Error, "another case", arguments)
		assert.Empty(t, tc.specs, arguments)

		status = plainBackground{shell: "/bin/sh", dir: t.TempDir(), offered: true}.Translate(tc, call)
		assert.Contains(t, status.Error, "another case", arguments)
		assert.Empty(t, tc.specs, arguments)
	}
}

// TestBashRefusedOnBothPaths: the plain path (no sandbox configured) and
// the sandboxed one refuse the same calls before any shell starts:
// arguments the runner would refuse or read otherwise, and computer_use
// without a desktop bridge.
func TestBashRefusedOnBothPaths(t *testing.T) {
	t.Parallel()

	for _, arguments := range []string{
		`{"command":"sleep 30","background":true,"computer_use":"yes"}`,
		`{"command":"echo hi","computer_use":true,"justification":"read notes"}`,
		`{"command":"echo hi","background":true,"computer_use":true,"justification":"read notes"}`,
		`{"command":"echo hi","max_output_length":0}`,
		`{"command":""}`,
		`not json`,
	} {
		call := llm.ToolCall{CallID: "c1", Arguments: arguments}
		tc := &testOperationContext{}
		status := sandboxedBash{plainShell: "/bin/sh", cwd: t.TempDir()}.decide(context.Background(), call)(tc)
		assert.NotEmpty(t, status.Error, "sandboxed %s", arguments)
		status = plainBackground{shell: "/bin/sh", dir: t.TempDir(), offered: true}.Translate(tc, call)
		assert.NotEmpty(t, status.Error, "plain %s", arguments)
		assert.Empty(t, tc.specs, arguments)
	}
}

// TestDesktopCheckAfterPreparation: a clear while the command's cache is
// prepared refuses the desktop command before its shell is submitted.
func TestDesktopCheckAfterPreparation(t *testing.T) {
	t.Parallel()

	computer := mcp.NewComputer(t.Context(), "test", nil, nil)
	defer computer.Close()
	script := computer.NewCommand("echo one")
	mode := &modeCell{}
	approved := &approvedCommand{command: "echo one", generation: script.Generation(), script: script, mode: mode}
	tc := &testOperationContext{}
	b := sandboxedBash{plainShell: "/bin/sh", cwd: t.TempDir(), commands: newCommands(t.Context(), 0), mode: mode}
	b.cache = func(string) error {
		computer.ForgetObservation()
		return nil
	}
	call := llm.ToolCall{Arguments: `{"command":"echo one","background":true}`}
	run := b.submitCommand(call, "echo one", approved, "", true, approval.Decision{Run: approval.Unsandboxed})
	require.Equal(t, errDesktopChanged.Error(), run(tc).Error)
	require.Empty(t, tc.specs, "no shell submitted")
}
