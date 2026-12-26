package embedded

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/sessionstore/localfile"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
	uahsession "github.com/viktordanov/uah/internal/session"
)

func shellWaitStatus(op operation.Operation) sessionstore.ToolCallStatus {
	return sessionstore.ToolCallStatus{TurnID: "waits", CallID: "wait", Status: tool.CallStatus{WaitingFor: []operation.ID{op.ID}}, Operations: []operation.Operation{op}}
}

func shellWaitItem(op operation.Operation) sessionstore.Item {
	return sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: shellWaitStatus(op)}
}

// Start at the state immediately after process.Wait. The shell cap limits
// concurrent processes only. Use real wait jobs and a real log without
// starting hundreds of processes.
func finishedShell(ss *sessionShells, dir, id string) *shell {
	sh := &shell{id: id, ss: ss, command: "check", exitCode: 1, groupGone: true, started: time.Now(), ended: time.Now(), done: make(chan struct{}), log: filepath.Join(dir, id+".log")}
	close(sh.done)
	ss.byID[id] = sh

	return sh
}

func TestShellHandleWaitNeedsReceipt(t *testing.T) {
	t.Parallel()

	var s shells
	dir := t.TempDir()
	held := map[string]string{}
	ss := s.attach("s", func(text string) (func(), bool) {
		end, ok := engine.ParseShellNotification(text)
		require.True(t, ok)
		held[end.ID] = text
		return func() { delete(held, end.ID) }, false
	}, nil)
	const n = 125
	// The commands alone must overflow the result limit even with short log paths.
	command := "check " + strings.Repeat("x", operation.DefaultMaxOutputLength/n)
	var ids []string
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("shell-%d", i)
		sh := finishedShell(ss, dir, id)
		sh.command = command
		ids = append(ids, id, " "+id)
		if i != n { // the last exit is still waiting for its first notification
			sh.told = true
			s.tell(sh)
		}
	}
	jobs := newShellJobs(t.Context(), &s, ss, "s", dir)
	op := completedShellOperation(t, jobs, "big", shellPlan{Op: shellOpWait, IDs: ids, TimeoutMS: 1000})
	result, err := operation.DecodeRemoteJobState(op)
	require.NoError(t, err)
	require.True(t, result.ResultTruncated)
	var handle shellHandle
	require.NoError(t, json.Unmarshal(result.Handle, &handle))
	require.LessOrEqual(t, len(result.Handle), shellHandleBytes)
	require.NotEmpty(t, handle.Exits)
	require.Less(t, len(handle.Exits), n)
	jobs.observe("other", shellWaitItem(op))
	require.Len(t, held, n-1, "the operation has not been recorded yet")
	replayWait(t, jobs, op, ss, held)
	jobs.observe("s", shellWaitItem(op)) // idempotent terminal observer
	require.Len(t, held, n-len(handle.Exits))
	for _, exit := range handle.Exits {
		require.NotContains(t, held, exit.ID)
	}
	require.Contains(t, held, "shell-124", "a held notification stays available")
	require.Contains(t, held, "shell-125", "a deferred notification is sent")
	for _, sh := range ss.byID {
		require.Zero(t, sh.waiters)
	}
	retry := shellPlan{Op: shellOpWait, IDs: []string{"shell-125", " shell-125 "}, TimeoutMS: 1000}
	completedShellJob(t, jobs, "retry", retry)
	require.NotContains(t, held, "shell-125")
	require.Contains(t, held, "shell-124")
	completedShellJob(t, jobs, "repeat", retry)
	require.Len(t, held, n-len(handle.Exits)-1)
	jobs.releaseWaits()
	t.Logf("%d exit proofs in %d bytes, %d via notifications", len(handle.Exits), len(result.Handle), n-len(handle.Exits))
}

// Persist the real operation and all remaining injected notifications.
// Replay them against the matching launch history after closing the log.
func replayWait(t *testing.T, jobs *shellJobs, op operation.Operation, ss *sessionShells, held map[string]string) {
	t.Helper()
	dir := t.TempDir()
	store, err := localfile.New(dir)
	require.NoError(t, err)
	_, err = store.Create(t.Context(), "s")
	require.NoError(t, err)
	log := newLogStore(store, filepath.Join(dir, "s.session.jsonl"), "s")
	log.AddObserver(jobs.observe)
	require.NoError(t, log.AppendTurn(t.Context(), "s", session.Turn{ID: "waits"}))
	call := llm.Item{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: "wait", Name: toolWaitShell}}
	require.NoError(t, log.AppendModelResponse(t.Context(), "s", sessionstore.ModelResponse{TurnID: "waits", Response: llm.Response{Output: []llm.Item{call}}}))
	require.NoError(t, log.AppendToolCallStatus(t.Context(), "s", shellWaitStatus(op)))
	for id, text := range held {
		in, err := messageInput(core.UserInput{ID: uahsession.InjectedIDPrefix + id, Text: text})
		require.NoError(t, err)
		require.NoError(t, log.AppendInput(t.Context(), "s", in))
	}
	require.NoError(t, log.Close())

	history := newToolHistory()
	for id, sh := range ss.byID {
		start := shellPlan{Op: shellOpStart, CallID: id, Shell: "/bin/sh", Command: sh.command}
		launch := savedShellResult(t, start, shellHandle{ID: id, Log: sh.log})
		history.shellResult(anchored(marker{}, compaction.Outcome{Started: 1, Sequence: 2, CallID: id, JobID: id}), launch)
	}
	_, _, _, _, err = lastUsage(t.Context(), store, "s", history)
	require.NoError(t, err)
	facts := history.handoff()
	require.Len(t, facts, len(ss.byID))
	require.Len(t, compaction.ExtractFacts(nil, facts...).Failing, len(ss.byID))
}

func TestShellWaitDeliveryCanceled(t *testing.T) {
	for _, mode := range []string{"during send", "after send", "cancel forwarded", "ended run", "changed result", "invalid plan", "competing wait"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var s shells
				var notes []string
				ss := s.attach("s", func(text string) (func(), bool) {
					notes = append(notes, text)
					return nil, true
				}, nil)
				dir := t.TempDir()
				sh := finishedShell(ss, dir, "shell-1")
				jobs := newShellJobs(ctx, &s, ss, "s", dir)
				plan := shellPlan{Op: shellOpWait, IDs: []string{sh.id, sh.id}, TimeoutMS: 1000}
				if mode == "invalid plan" {
					plan.Command = "unexpected"
				}
				op := shellOperation(t, "first", plan)
				require.NoError(t, jobs.AddRemoteJob(op))
				require.Equal(t, operation.StatusAwaiting, (<-jobs.RemoteJobUpdates()).Status)
				synctest.Wait()
				require.Equal(t, 1, sh.waiters)
				require.Empty(t, notes)
				if mode == "during send" {
					require.NoError(t, jobs.CancelRemoteJob(op.ID, "stop"))
					synctest.Wait()
					require.Equal(t, operation.StatusCanceled, (<-jobs.RemoteJobUpdates()).Status)
				} else {
					update := <-jobs.RemoteJobUpdates()
					require.Equal(t, operation.StatusCompleted, update.Status)
					require.Empty(t, notes)
					switch mode {
					case "cancel forwarded":
						require.NoError(t, jobs.CancelRemoteJob(op.ID, "stop"))
						require.Zero(t, sh.waiters)
					case "invalid plan": // the coordinator recorded a handle replay cannot validate
					case "ended run":
						jobs.releaseWaits()
					case "changed result":
						update.State = append(update.State, ' ')
					case "competing wait":
						completedShellJob(t, jobs, "second", plan)
						update.Status = operation.StatusCanceled
					default:
						update.Status = operation.StatusCanceled
					}
					jobs.observe("s", shellWaitItem(update))
					jobs.observe("s", shellWaitItem(update))
				}
				jobs.releaseWaits()
				synctest.Wait()
				require.Zero(t, sh.waiters)
				if mode == "competing wait" {
					require.True(t, sh.consumed)
					require.Empty(t, notes)
				} else {
					require.False(t, sh.consumed)
					require.Len(t, notes, 1)
				}
			})
		})
	}
}

func TestShellWaitCanceledBeforeAwait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s shells
		dir := t.TempDir()
		ss := s.attach("s", nil, nil)
		sh := finishedShell(ss, dir, "shell-1")
		jobs := newShellJobs(t.Context(), &s, ss, "s", dir)
		op := shellOperation(t, "first", shellPlan{Op: shellOpWait, IDs: []string{sh.id}})
		require.NoError(t, jobs.AddRemoteJob(op))
		synctest.Wait()
		require.NoError(t, jobs.CancelRemoteJob(op.ID, "stop"))
		synctest.Wait()
		require.Equal(t, operation.StatusCanceled, (<-jobs.RemoteJobUpdates()).Status)
		synctest.Wait()
		require.Zero(t, sh.waiters)
		require.False(t, sh.consumed)
	})
}
