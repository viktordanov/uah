package embedded

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/sandbox"
)

// The actual request can lag a durable correction or clear. A stale
// request must not suppress a new render or overwrite a later cache entry.
func TestPreparedModesInvalidation(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	var probes atomic.Int32
	var block atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	getenv := func(key string) string {
		switch key {
		case "HOME":
			return home
		case "SHELL":
			probes.Add(1)
			if block.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			return "/bin/sh"
		}
		return ""
	}
	w := wiring{
		e: New(Config{Getenv: getenv, Sandbox: &sandbox.Policy{Workspace: root}}), getenv: getenv,
		prepared: &preparedState{}, grants: sandbox.NewGrants(root, nil), mode: &modeCell{mode: approval.ModeWorkspace},
	}
	w.l.SessionsDir = t.TempDir()
	w.prepared.modes.remember(permissionState{mode: approval.ModeWorkspace}, nil)
	send := w.permissionRequest(core.Request{SessionID: "s", Workspace: root})
	built := llm.Request{Input: []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "task"}}}}
	request := func(render bool) {
		t.Helper()
		before := probes.Load()
		view := send(t.Context(), built)
		require.Len(t, view.Input, 2)
		assert.Equal(t, render, probes.Load() > before)
	}
	w.mode.set(approval.ModeReadOnly)
	request(true)
	request(false)
	w.mode.set(approval.ModeReadOnly)
	request(false)
	w.mode.set(approval.ModeWorkspace)
	w.mode.set(approval.ModeReadOnly)
	request(true)
	durable := contextprep.Update(contextprep.SandboxTopic, "recorded read-only")
	w.prepared.modes.remember(permissionState{mode: approval.ModeReadOnly}, []core.UserInput{{Text: durable}})
	delivered := llm.Request{Input: []llm.Item{{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleDeveloper, Text: durable}}}}
	assert.Equal(t, delivered, send(t.Context(), delivered), "durable guidance supersedes the correction")
	request(true)
	request(false)
	w.prepared.modes.remember(permissionState{mode: approval.ModeReadOnly}, []core.UserInput{{Text: contextprep.Empty}})
	request(true)
	w.mode.set(approval.ModeWorkspace)
	assert.Equal(t, built, send(t.Context(), built))
	view := send(t.Context(), delivered)
	require.Len(t, view.Input, 2)
	assert.Contains(t, view.Input[1].Data.(llm.Message).Text, "Current permission mode: workspace.")

	w.mode.set(approval.ModeAuto)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	block.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		send(ctx, built)
	}()
	<-entered
	cancel()
	resume()
	<-done
	request(true)
	request(false)
	require.True(t, w.grants.Add(sandbox.ResolvePath(t.TempDir()), sandbox.GrantApproved))
	request(true)
	request(false)
}

func TestPreparedModesClearOrder(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	getenv := func(key string) string {
		if key == "HOME" {
			return home
		}
		return ""
	}
	w := wiring{e: New(Config{Getenv: getenv}), getenv: getenv, prepared: &preparedState{}, mode: &modeCell{mode: approval.ModeReadOnly}}
	w.prepared.modes.remember(permissionState{mode: approval.ModeWorkspace}, nil)
	call := w.permissionRequest(core.Request{SessionID: "s", Workspace: t.TempDir()})
	msg := func(role llm.Role, text string) llm.Item {
		return llm.Item{Type: llm.ItemMessage, Data: llm.Message{Role: role, Text: text}}
	}
	for _, late := range []string{contextprep.Open + "\nold\n" + contextprep.Close, contextprep.Update(contextprep.SandboxTopic, "previous policy"), contextprep.Empty} {
		in := []llm.Item{msg(llm.RoleUser, "before"), msg(llm.RoleDeveloper, late), msg(llm.RoleAssistant, "answer")}
		out := call(t.Context(), llm.Request{Input: in})
		require.Len(t, out.Input, 4)
		assert.Equal(t, in[:2], out.Input[:2])
		assert.Contains(t, out.Input[2].Data.(llm.Message).Text, "Current permission mode: read-only.")
		assert.Equal(t, in[2], out.Input[3])
		progress := &progressRequest{deadlines: map[marker]deadlineUpdate{
			{id: "job", n: 1}: {call: 1, output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload}}},
		}}
		ctx := context.WithValue(t.Context(), progressRequestKey{}, progress)
		view := progress.project(in, in, nil, nil)
		withProgress := call(ctx, llm.Request{Input: view})
		require.Equal(t, out.Input, withProgress.Input[:len(out.Input)])
		// Even a user who pasted the identical text still moves guidance.
		again := call(ctx, llm.Request{Input: append(view, view[len(view)-1])})
		require.Equal(t, out.Input[2], again.Input[len(again.Input)-1])
		// A covered result can stop being a user-role orphan note when a
		// later tool call reuses its ID. Recompute the position on replay.
		retained := &progressRequest{prior: *progress.projected}
		ctx = context.WithValue(t.Context(), progressRequestKey{}, retained)
		changed := []llm.Item{factResult("old", "late"), in[1], in[2], msg(llm.RoleUser, "steer"), in[2]}
		replayed := retained.project(changed, changed, nil, nil)
		latest := call(ctx, llm.Request{Input: replayed})
		require.Equal(t, out.Input[2], latest.Input[len(latest.Input)-2])
	}
}

func TestPreparedModesGrantDuringProbe(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	grants := sandbox.NewGrants(root, nil)
	extra := sandbox.ResolvePath(t.TempDir())
	var probes int
	getenv := func(key string) string {
		if key == "HOME" {
			return home
		}
		if key == "SHELL" {
			probes++
			if probes == 1 {
				require.True(t, grants.Add(extra, sandbox.GrantApproved))
			}
		}

		return ""
	}
	w := wiring{
		e: New(Config{Getenv: getenv, Sandbox: &sandbox.Policy{Workspace: root}}), getenv: getenv,
		prepared: &preparedState{}, grants: grants, mode: &modeCell{mode: approval.ModeWorkspace},
	}
	w.l.SessionsDir = t.TempDir()
	w.prepared.modes.remember(permissionState{mode: approval.ModeReadOnly}, nil)
	send := w.permissionRequest(core.Request{SessionID: "s", Workspace: root})
	first := send(t.Context(), llm.Request{})
	require.Positive(t, probes)
	before := probes
	require.Equal(t, first, send(t.Context(), llm.Request{}))
	require.Equal(t, before, probes, "the first request must have rendered the final grant version")
}

func TestPreparedModesConfiguredRootDuringProbe(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	first, second := sandbox.ResolvePath(t.TempDir()), sandbox.ResolvePath(t.TempDir())
	link := filepath.Join(t.TempDir(), "writable")
	require.NoError(t, os.Symlink(first, link))
	var probes int
	getenv := func(key string) string {
		if key == "HOME" {
			return home
		}
		if key == "SHELL" {
			probes++
			if probes == 1 {
				require.NoError(t, os.Remove(link))
				require.NoError(t, os.Symlink(second, link))
			}
			return "/bin/sh"
		}

		return ""
	}
	policy := &sandbox.Policy{Workspace: root, WritableRoots: []string{link}}
	w := wiring{
		e: New(Config{Getenv: getenv, Sandbox: policy}), getenv: getenv,
		prepared: &preparedState{}, grants: sandbox.NewGrants(root, nil), mode: &modeCell{mode: approval.ModeWorkspace},
		bash: &llm.Tool{Type: llm.ToolFunction, Name: tool.BashName, Description: "Shell", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}},
	}
	w.l.SessionsDir = t.TempDir()
	w.prepared.modes.remember(permissionState{mode: approval.ModeReadOnly}, nil)
	send := w.permissionRequest(core.Request{SessionID: "s", Workspace: root})
	model := llm.Request{Tools: []llm.Tool{*w.bash}}
	got := send(t.Context(), model)
	require.Positive(t, probes)
	require.Len(t, got.Input, 1)
	assert.Contains(t, got.Tools[0].Description, second)
	assert.NotContains(t, got.Tools[0].Description, first)
	text := got.Input[0].Data.(llm.Message).Text
	assert.NotContains(t, text, first)
	if _, err := (sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: root}).Wrap([]string{"/bin/sh"}); err == nil {
		assert.Contains(t, text, second)
	}
	before := probes
	assert.Equal(t, got, send(t.Context(), model))
	assert.Equal(t, before, probes)
	assert.Equal(t, "Shell", model.Tools[0].Description)
	assert.Empty(t, model.Input)
}
