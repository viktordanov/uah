package embedded_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	runner "github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

func TestResumeInterruptedDesktop(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Calls: []fakellm.Call{call("computer_use", `{"action":"inspect","app":"Notes"}`)}},
		fakellm.Reply{Text: "declined"}, fakellm.Reply{Text: "resumed"})
	cfg := preparedConfig(e)
	cfg.ComputerUse = true
	cfg.Approver = approval.New(approval.Config{Policy: approval.OnRequest})
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := openInteractivePrepared(t, cfg, settings)
	_, err := s.Submit("inspect Notes")
	require.NoError(t, err)
	p := ev.until("desktop approval", isA[session.ApprovalRequested]).(session.ApprovalRequested)
	require.NoError(t, s.Resolve(p.ID, approval.Decline))
	ev.until("idle", isA[session.Idle])
	id := s.ID()
	require.NoError(t, s.Close())

	journal := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
	raw, err := os.ReadFile(journal)
	require.NoError(t, err)
	n := statusBoundary(t, raw, operation.StatusReady)
	require.NoError(t, os.WriteFile(journal, raw[:n], 0o600))
	store, err := localfile.New(filepath.Dir(journal))
	require.NoError(t, err)
	state, err := store.Resume(t.Context(), runner.ID(id))
	require.NoError(t, err)
	require.Len(t, state.Operations, 1)
	op := state.Operations[0]
	op.Status = operation.StatusAwaiting
	require.NoError(t, store.SaveOperation(t.Context(), runner.ID(id), op))
	s, ev = preparedSession(t, cfg, settings, id)
	send(t, s, ev, "continue")
	require.Zero(t, countKind[session.ApprovalRequested](ev.all))
	reqs := e.llm.Requests()
	require.Equal(t, 3, len(reqs))
	require.Len(t, reqs[2].ToolOutputs, 1)
	require.Contains(t, reqs[2].ToolOutputs[0], "interrupted")
}

func TestDispatchSyncsTheWholeBatch(t *testing.T) {
	syncs := embedded.WatchSyncs(t)
	e := newEnv(t, fakellm.Reply{Commands: []string{"echo one", "echo two"}}, fakellm.Reply{Text: "done"})
	s, ev := e.open(t, e.embedded(), "")
	ask(t, s, ev, "two commands")
	name := s.ID() + ".session.jsonl"
	require.NoError(t, s.Close())
	require.ElementsMatch(t, []string{"one\n", "two\n"}, e.llm.Requests()[1].ToolOutputs)
	raw, err := os.ReadFile(filepath.Join(e.StateDir, "sessions", name))
	require.NoError(t, err)
	first := statusBoundary(t, raw, operation.StatusReady)
	last := first + statusBoundary(t, raw[first:], operation.StatusReady)
	durable := syncs(name)
	require.NotContains(t, durable, int64(first), "the first operation can wait for the rest of the batch")
	require.Contains(t, durable, int64(last), "all ready states are durable before the first dispatch")
}

// A command may have run before the coordinator wrote the manager's first
// update. Stop the journal at that boundary, keeping the real side effect.
func TestResumeUncertainCommand(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "old answer"}, fakellm.Reply{Text: "SUMMARY"},
		fakellm.Reply{Commands: []string{"echo once >> crash-counter; echo original-result"}}, fakellm.Reply{Text: "done"})
	hits := embedded.WatchCheckpointRestores(t, e.Workspace)
	s, ev := e.open(t, e.compacting(0), "")
	ask(t, s, ev, "first")
	require.NoError(t, s.Compact())
	ask(t, s, ev, "second")
	id := s.ID()
	require.NoError(t, s.Close())
	require.Contains(t, e.llm.Requests()[3].ToolOutputs[0], "original-result")

	dir := filepath.Join(e.StateDir, "sessions")
	journal := filepath.Join(dir, id+".session.jsonl")
	raw, err := os.ReadFile(journal)
	require.NoError(t, err)
	ready := statusBoundary(t, raw, operation.StatusReady)
	require.True(t, bytes.HasPrefix(raw[ready:], []byte(`{"type":"operation"`)))
	store, err := localfile.New(dir)
	require.NoError(t, err)
	result := completedToolStatus(t, store, runner.ID(id))
	var first *fakellm.Request
	for _, path := range []string{"checkpoint", "partial", "rewind"} {
		t.Run(path, func(t *testing.T) {
			n := ready
			if path == "partial" {
				n += 14 // a torn operation marker must fall back to complete replay
			}
			require.NoError(t, os.WriteFile(journal, raw[:n], 0o600))
			if path == "rewind" {
				// A steer between statuses can be rewound. This hides the
				// result while the unfiltered store knows the command ended.
				ctx := t.Context()
				require.NoError(t, store.AppendInput(ctx, runner.ID(id), inbox.Input{Kind: inbox.InputExternal, ID: "later", Payload: []byte(`"later steer"`)}))
				require.NoError(t, store.AppendToolCallStatus(ctx, runner.ID(id), result))
				_, _, err := e.compacting(0).Rewind(ctx, id, "later")
				require.NoError(t, err)
			}
			for i := range 2 {
				resumed, events := e.open(t, e.compacting(0), id)
				ask(t, resumed, events, "resume")
				require.NoError(t, resumed.Close())
				counter, err := os.ReadFile(filepath.Join(e.Workspace, "crash-counter"))
				require.NoError(t, err)
				require.Equal(t, "once\n", string(counter))
				state, err := store.Resume(t.Context(), runner.ID(id))
				require.NoError(t, err)
				require.Empty(t, state.Operations, "the interruption must be terminal")
				requests := e.llm.Requests()
				last := requests[len(requests)-1]
				require.Len(t, last.ToolOutputs, 1)
				require.Contains(t, last.ToolOutputs[0], "outcome is unknown")
				require.NotContains(t, last.ToolOutputs[0], "original-result")
				require.NotContains(t, last.UserTexts, "later steer")
				if i == 0 {
					launches := hits()
					require.Equal(t, path == "checkpoint", launches[len(launches)-1])
					if first == nil {
						first = &last
					} else {
						require.Equal(t, *first, last, "restoring via checkpoint and replay must agree")
					}
				}
			}
		})
	}
}

func completedToolStatus(t *testing.T, store *localfile.Store, id runner.ID) sessionstore.ToolCallStatus {
	t.Helper()
	page, err := store.Items(t.Context(), id, sessionstore.BeforeFirst, 100)
	require.NoError(t, err)
	var result sessionstore.ToolCallStatus
	for _, item := range page.Items {
		if status, ok := item.Data.(sessionstore.ToolCallStatus); ok {
			result = status
		}
	}
	require.Len(t, result.Operations, 1)
	require.Equal(t, operation.StatusCompleted, result.Operations[0].Status)

	return result
}

// A crash before dispatch leaves the same record as one just after the
// side effect. Even a genuinely unstarted command must not be sent again.
func TestResumeNeverStartedCommand(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "resumed"})
	store, err := localfile.New(filepath.Join(e.StateDir, "sessions"))
	require.NoError(t, err)
	const id = "16236f5a-b2d0-41bd-90c7-8b78fdd29a50"
	ctx := t.Context()
	_, err = store.Create(ctx, id)
	require.NoError(t, err)
	require.NoError(t, store.AppendInput(ctx, id, inbox.Input{ID: "start", Kind: inbox.InputExternal, Payload: []byte(`"start"`)}))
	require.NoError(t, store.AppendTurn(ctx, id, runner.Turn{ID: "turn", Type: runner.TurnRegular}))
	const cmd = "echo started > prestart"
	call := llm.ToolCall{CallID: "call", Name: tool.BashName, Arguments: `{"command":"` + cmd + `"}`}
	resp := llm.Response{Output: []llm.Item{{Type: llm.ItemToolCall, Data: call}}}
	require.NoError(t, store.AppendModelResponse(ctx, id, sessionstore.ModelResponse{TurnID: "turn", Response: resp}))
	spec, err := operation.NewShellSpec(operation.ShellInput{Command: cmd, Shell: "/bin/sh", Directory: e.Workspace}, t.TempDir(), 4096)
	require.NoError(t, err)
	op := operation.Operation{ID: "cmd", Status: operation.StatusReady, Type: spec.Type, Version: spec.Version, State: spec.State, MaxOutputLength: spec.MaxOutputLength}
	status := sessionstore.ToolCallStatus{TurnID: "turn", CallID: call.CallID, Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}}, Operations: []operation.Operation{op}}
	require.NoError(t, store.AppendToolCallStatus(ctx, id, status))
	s, ev := e.open(t, e.embedded(), id)
	ask(t, s, ev, "resume")
	require.NoError(t, s.Close())
	require.NoFileExists(t, filepath.Join(e.Workspace, "prestart"))
	requests := e.llm.Requests()
	require.Len(t, requests, 1)
	require.Len(t, requests[0].ToolOutputs, 1)
	require.Contains(t, requests[0].ToolOutputs[0], "outcome is unknown")
}

// A patch is a remote job. Even if its initial Ready status is the
// only visible item, the operation log may have the complete result.
func TestResumePatchUsesLatestOperation(t *testing.T) {
	for _, status := range []operation.Status{operation.StatusReady, operation.StatusAwaiting, operation.StatusCompleted} {
		t.Run(string(status), func(t *testing.T) {
			syncs := embedded.WatchSyncs(t)
			e := newEnv(t, applyPatch("*** Add File: result.txt\n+patched")...)
			s, ev := e.open(t, e.embedded(), "")
			ask(t, s, ev, "apply the patch")
			id := runner.ID(s.ID())
			require.NoError(t, s.Close())
			name := string(id) + ".session.jsonl"
			dir := filepath.Join(e.StateDir, "sessions")
			store, err := localfile.New(dir)
			require.NoError(t, err)
			result := completedToolStatus(t, store, id)
			target := filepath.Join(e.Workspace, "result.txt")
			require.Equal(t, "patched\n", readFile(t, target))
			require.NoError(t, os.Rename(target, target+".saved"))
			path := filepath.Join(dir, name)
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			n := statusBoundary(t, raw, operation.StatusReady)
			require.Contains(t, syncs(name), int64(n))
			if status == operation.StatusAwaiting {
				record, _, ok := bytes.Cut(raw[n:], []byte{'\n'})
				require.True(t, ok)
				require.Contains(t, string(record), `"Status":"awaiting"`)
				n += len(record) + 1
				require.NoError(t, os.WriteFile(target, []byte("later edit\n"), 0o600))
			}
			require.NoError(t, os.WriteFile(path, raw[:n], 0o600))
			if status == operation.StatusCompleted {
				require.NoError(t, store.SaveOperation(t.Context(), id, result.Operations[0]))
			}
			resumed, events := e.open(t, e.embedded(), string(id))
			ask(t, resumed, events, "resume")
			require.NoError(t, resumed.Close())
			if status == operation.StatusAwaiting {
				require.Equal(t, "later edit\n", readFile(t, target))
			} else {
				require.NoFileExists(t, target, "the owner moved the file after the first write")
			}
			requests := e.llm.Requests()
			require.Len(t, requests, 3)
			require.Len(t, requests[2].ToolOutputs, 1)
			if status == operation.StatusCompleted {
				require.Equal(t, requests[1].ToolOutputs, requests[2].ToolOutputs)
			} else {
				require.Contains(t, requests[2].ToolOutputs[0], "outcome is unknown")
			}
		})
	}
}
