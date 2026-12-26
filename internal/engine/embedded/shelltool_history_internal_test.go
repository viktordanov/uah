package embedded

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/operation"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine"
)

func shellOperation(t *testing.T, id string, plan shellPlan) operation.Operation {
	t.Helper()
	data, err := json.Marshal(plan)
	require.NoError(t, err)
	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{Type: shellPlanType, Version: shellPlanVersion, Data: data})
	require.NoError(t, err)
	return operation.Operation{ID: operation.ID(id), Status: operation.StatusReady, Type: spec.Type, Version: spec.Version, State: spec.State, MaxOutputLength: spec.MaxOutputLength}
}

func completedShellOperation(t *testing.T, jobs *shellJobs, id string, plan shellPlan) operation.Operation {
	t.Helper()
	op := shellOperation(t, id, plan)
	require.NoError(t, jobs.AddRemoteJob(op))
	for _, expected := range []operation.Status{operation.StatusAwaiting, operation.StatusCompleted} {
		select {
		case op = <-jobs.RemoteJobUpdates():
			require.Equal(t, expected, op.Status)
		case <-time.After(5 * time.Second):
			t.Fatal("shell job did not finish")
		}
	}
	return op
}

func completedShellJob(t *testing.T, jobs *shellJobs, id string, plan shellPlan) operation.RemoteJobState {
	t.Helper()
	op := completedShellOperation(t, jobs, id, plan)
	jobs.observe("s", shellWaitItem(op))
	data, err := json.Marshal(plan)
	require.NoError(t, err)
	st, err := operation.DecodeRemoteJobState(op)
	require.NoError(t, err)
	require.JSONEq(t, string(data), string(st.Plan.Data), "the coordinator's plan must not change")

	return st
}

func TestShellHandleBoundedWait(t *testing.T) {
	t.Parallel()

	var s shells
	t.Cleanup(s.close)
	dir := t.TempDir()
	jobs := newShellJobs(t.Context(), &s, s.attach("s", nil, nil), "s", filepath.Join(dir, "logs"))
	cmd := "printf '%s' '" + strings.Repeat("<&>", 650) + "'; exit 9"
	start := shellPlan{Op: shellOpStart, CallID: "start", Shell: "/bin/sh", Directory: dir, Command: cmd}
	launch := completedShellJob(t, jobs, "launch", start)
	var handle shellHandle
	require.NoError(t, json.Unmarshal(launch.Handle, &handle))
	require.NotEmpty(t, handle.ID)
	ids := make([]string, 32)
	for i := range ids {
		ids[i] = handle.ID
	}
	wait := shellPlan{Op: shellOpWait, IDs: ids, TimeoutMS: 3000}
	result := completedShellJob(t, jobs, "wait", wait)
	require.True(t, result.ResultTruncated, "the model-facing cap was exercised")
	require.LessOrEqual(t, len(result.Handle), 8<<10, "duplicate IDs and escaped output must not inflate the journal")
	require.NotContains(t, string(result.Handle), "command")
	require.NotContains(t, string(result.Handle), handle.Log)
	var evidence shellHandle
	require.NoError(t, json.Unmarshal(result.Handle, &evidence))
	require.Empty(t, evidence.Ends)
	tail := compaction.FailureTail(strings.Repeat("<&>", 650))
	require.Equal(t, []shellExit{{ID: handle.ID, Ref: shellRef(handle.Log, cmd), ExitCode: new(9), Tail: tail}}, evidence.Exits)
	t.Logf("one exit in %d bytes for %d requested IDs", len(result.Handle), len(ids))

	// Separate calls can be rewound independently. Each carries a proof
	// but all three receipts resolve to just one launch operation.
	again := completedShellJob(t, jobs, "again", shellPlan{Op: shellOpWait, IDs: []string{" " + handle.ID + " "}, TimeoutMS: 1000})
	stop := completedShellJob(t, jobs, "stop", shellPlan{Op: shellOpKill, IDs: []string{handle.ID}})
	history := newToolHistory()
	history.shellResult(anchored(marker{}, compaction.Outcome{Started: 1, Sequence: 2, CallID: "start", JobID: "launch"}), launch)
	for i, st := range []operation.RemoteJobState{result, again, stop} {
		require.JSONEq(t, string(result.Handle), string(st.Handle))
		history.shellResult(anchored(marker{}, compaction.Outcome{Sequence: uint64(3 + i)}), st)
	}
	require.Len(t, history.events, 3)
	facts := history.handoff()
	require.Len(t, facts, 1)
	require.Equal(t, compaction.Outcome{Started: 1, Sequence: 3, CallID: "start", JobID: "launch", Directory: dir, Command: cmd, Exit: new(9), Tail: tail}, facts[0])
}

func TestShellHandleNonTerminal(t *testing.T) {
	t.Parallel()

	var s shells
	t.Cleanup(s.close)
	dir := t.TempDir()
	jobs := newShellJobs(t.Context(), &s, s.attach("s", nil, nil), "s", filepath.Join(dir, "logs"))
	start := shellPlan{Op: shellOpStart, CallID: "start", Shell: "/bin/sh", Directory: dir, Command: "exec sleep 10"}
	launch := completedShellJob(t, jobs, "launch", start)
	var handle shellHandle
	require.NoError(t, json.Unmarshal(launch.Handle, &handle))
	wait := completedShellJob(t, jobs, "poll", shellPlan{Op: shellOpWait, IDs: []string{handle.ID, handle.ID}, TimeoutMS: 1})
	require.Empty(t, wait.Handle)
	require.Equal(t, 2, strings.Count(wait.TerminalResult, `"state":"running"`))
	stopped := completedShellJob(t, jobs, "stop", shellPlan{Op: shellOpKill, IDs: []string{handle.ID}})
	require.Empty(t, stopped.Handle)
	require.Contains(t, stopped.TerminalResult, `"state":"killed"`)
}

func TestShellHandleWholeExitsBeforeDiagnostics(t *testing.T) {
	t.Parallel()

	end := engine.ShellEnd{State: engine.ShellExited, Command: "build", Log: "/log", ExitCode: new(1), Tail: strings.Repeat("\x01", 2000)}
	var ends []engine.ShellEnd
	for i := range 500 {
		end.ID = fmt.Sprintf("shell-%d", i+1)
		ends = append(ends, end, end)
	}
	for _, n := range []int{maxShells, 500} {
		data := shellHandle{Exits: shellExits(ends[:2*n])}.encoded()
		require.LessOrEqual(t, len(data), 8<<10)
		require.Equal(t, data, shellHandle{Exits: shellExits(ends[:2*n])}.encoded())
		var got shellHandle
		require.NoError(t, json.Unmarshal(data, &got))
		require.GreaterOrEqual(t, len(got.Exits), maxShells)
		require.Less(t, len(got.Exits), 500)
		diagnostics := 0
		for i, v := range got.Exits {
			require.Equal(t, ends[2*i].ID, v.ID)
			require.Equal(t, new(1), v.ExitCode)
			if v.Tail != "" {
				require.Equal(t, compaction.FailureTail(end.Tail), v.Tail)
				diagnostics++
			}
		}
		if n == maxShells {
			require.Positive(t, diagnostics)
			require.Less(t, diagnostics, maxShells)
		}
		t.Logf("%d exits and %d escaped tails from %d distinct shells in %d bytes", len(got.Exits), diagnostics, n, len(data))
	}
	end.ExitCode = new(0)
	require.Equal(t, []shellExit{{ID: end.ID, Ref: shellRef(end.Log, end.Command), ExitCode: new(0)}}, shellExits([]engine.ShellEnd{end}))
	require.Empty(t, shellHandle{ID: "shell-1", Log: strings.Repeat("<", shellHandleBytes)}.encoded())
}

func savedShellResult(t *testing.T, plan shellPlan, handle shellHandle) operation.RemoteJobState {
	t.Helper()
	data, err := json.Marshal(plan)
	require.NoError(t, err)
	raw, err := json.Marshal(handle)
	require.NoError(t, err)

	return operation.RemoteJobState{
		Plan:   operation.RemoteJobPlan{Type: shellPlanType, Version: shellPlanVersion, Data: data},
		Handle: raw, TerminalResult: `{"shells":[{"shell_id":"shell-1","exit_code":0}]}`,
	}
}

func replayShellResults(launch, wait operation.RemoteJobState) []compaction.Outcome {
	history := newToolHistory()
	history.shellResult(anchored(marker{}, compaction.Outcome{Started: 1, Sequence: 2, CallID: "start", JobID: "job"}), launch)
	history.shellResult(anchored(marker{}, compaction.Outcome{Started: 3, Sequence: 4, CallID: "wait", JobID: "poll"}), wait)
	var out []compaction.Outcome
	for _, event := range history.events {
		if start, ok := history.resolved(event); ok {
			out = append(out, start.Outcome)
		}
	}

	return out
}

func TestShellHandleLegacyReplay(t *testing.T) {
	t.Parallel()

	start := shellPlan{Op: shellOpStart, CallID: "start", Shell: "/bin/sh", Command: "build"}
	launch := savedShellResult(t, start, shellHandle{ID: "shell-1", Log: "/log"})
	wait := shellPlan{Op: shellOpWait, IDs: []string{"shell-1", "shell-2", "shell-1", "shell-3", "shell-2"}}
	failed := engine.ShellEnd{State: engine.ShellExited, ID: "shell-1", Log: "/log", Command: "build", ExitCode: new(1), Tail: strings.Repeat("β", 900)}
	running := engine.ShellEnd{State: engine.ShellRunning, ID: "shell-2", Log: "/log2", Command: "server"}
	killed := engine.ShellEnd{State: engine.ShellKilled, ID: "shell-3", Log: "/log3", Command: "stop", ExitCode: new(143)}
	legacy := shellHandle{Ends: []engine.ShellEnd{failed, running, failed, killed, running}}
	require.Empty(t, legacy.encoded(), "writers never emit full legacy arrays")
	state := savedShellResult(t, wait, legacy)
	require.Equal(t, []compaction.Outcome{{Started: 1, Sequence: 4, CallID: "start", JobID: "job", Command: "build", Exit: new(1), Tail: compaction.FailureTail(failed.Tail)}}, replayShellResults(launch, state))
	for _, mutate := range []func(*engine.ShellEnd){
		func(e *engine.ShellEnd) { e.State = engine.ShellRunning },
		func(e *engine.ShellEnd) { e.State = "unknown" },
		func(e *engine.ShellEnd) { e.ExitCode = new(0) },
		func(e *engine.ShellEnd) { e.Command = "different" },
		func(e *engine.ShellEnd) { e.Tail = strings.Repeat("!", shellHandleBytes) },
	} {
		legacy.Ends[2] = failed
		mutate(&legacy.Ends[2])
		require.Empty(t, replayShellResults(launch, savedShellResult(t, wait, legacy)))
	}
}

func TestShellHandleRejectsCorruptLinks(t *testing.T) {
	t.Parallel()

	start := shellPlan{Op: shellOpStart, CallID: "start", Shell: "/bin/sh", Command: "build"}
	handle := shellHandle{ID: "shell-1", Log: "/log"}
	launch := savedShellResult(t, start, handle)
	wait := shellPlan{Op: shellOpWait, IDs: []string{"shell-1"}}
	exit := shellExit{ID: "shell-1", Ref: shellRef("/log", "build"), ExitCode: new(0), Tail: "not a failure"}
	result := shellHandle{Exits: []shellExit{exit}}
	poll := savedShellResult(t, wait, result)
	require.Equal(t, []compaction.Outcome{{Started: 1, Sequence: 4, CallID: "start", JobID: "job", Command: "build", Exit: new(0)}}, replayShellResults(launch, poll))
	for name, mutate := range map[string]func(*operation.RemoteJobState){
		"missing":          func(s *operation.RemoteJobState) { s.Handle = nil },
		"malformed":        func(s *operation.RemoteJobState) { s.Handle = []byte("{") },
		"unsupported":      func(s *operation.RemoteJobState) { s.Plan.Version++ },
		"wrong kind":       func(s *operation.RemoteJobState) { s.Plan.Type = "unknown" },
		"failed":           func(s *operation.RemoteJobState) { s.TerminalError = "failed" },
		"unknown member":   func(s *operation.RemoteJobState) { s.Handle = []byte(`{"junk":true,` + string(s.Handle[1:])) },
		"duplicate member": func(s *operation.RemoteJobState) { s.Handle = []byte(`{"exits":[],` + string(s.Handle[1:])) },
		"mixed formats":    func(s *operation.RemoteJobState) { s.Handle = []byte(`{"ends":[],` + string(s.Handle[1:])) },
		"forged launch":    func(s *operation.RemoteJobState) { s.Handle = []byte(`{"shell_id":"shell-1",` + string(s.Handle[1:])) },
		"forged plan":      func(s *operation.RemoteJobState) { s.Plan.Data = []byte(`{"op":"wait",` + string(s.Plan.Data[1:])) },
	} {
		t.Run(name, func(t *testing.T) {
			other, bad := launch, poll
			mutate(&other)
			mutate(&bad)
			require.Empty(t, replayShellResults(other, poll))
			require.Empty(t, replayShellResults(launch, bad))
		})
	}
	for _, p := range []shellPlan{
		{Op: shellOpWait, IDs: []string{"shell-2"}},
		{Op: shellOpWait, IDs: wait.IDs, Command: "build"},
		{Op: shellOpKill, IDs: []string{"shell-1", "shell-2"}},
		{Op: "other", IDs: wait.IDs},
	} {
		require.Empty(t, replayShellResults(launch, savedShellResult(t, p, result)))
	}
	for _, bad := range []shellExit{
		{ID: "shell-1", Ref: exit.Ref},
		{ID: "shell-1", Ref: exit.Ref, ExitCode: new(-1)},
		{ID: "shell-1", Ref: exit.Ref, ExitCode: new(256)},
		{ID: "shell-1", Ref: exit.Ref, ExitCode: new(1)},
		{ID: "shell-1", Ref: strings.Repeat("z", 64), ExitCode: new(0)},
		{ID: "shell-1", Ref: shellRef("/prior", "build"), ExitCode: new(0)},
		{ID: "shell-2", Ref: exit.Ref, ExitCode: new(0)},
	} {
		// A contradictory later entry invalidates the whole proof.
		require.Empty(t, replayShellResults(launch, savedShellResult(t, wait, shellHandle{Exits: []shellExit{exit, bad}})))
	}
	start.Command = "different"
	require.Empty(t, replayShellResults(savedShellResult(t, start, handle), poll))
	start.Command, start.CallID = "build", "other"
	require.Empty(t, replayShellResults(savedShellResult(t, start, handle), poll))
}

func TestShellHandleReusedLaunch(t *testing.T) {
	t.Parallel()

	h := newToolHistory()
	handle := shellHandle{ID: "shell-1", Log: "/log"}
	start := func(seq uint64, job string) {
		plan := shellPlan{Op: shellOpStart, CallID: job, Shell: "/bin/sh", Directory: "/" + job, Command: "build"}
		h.shellResult(anchored(marker{id: job, n: 1}, compaction.Outcome{
			Started: seq, Sequence: seq + 2, CallID: job, JobID: job,
		}), savedShellResult(t, plan, handle))
	}
	end := func(seq uint64, code int) {
		h.shellEnd(anchored(marker{}, compaction.Outcome{Sequence: seq}), engine.ShellEnd{
			ID: "shell-1", Log: "/log", State: engine.ShellExited, Command: "build", ExitCode: &code,
		})
	}
	end(1, 5) // no prior launch
	start(2, "old")
	end(5, 23)
	end(8, 24) // after the new call but before its launch job completed
	start(7, "new")
	end(10, 24) // wait and notification for the new launch
	_, ok := h.resolved(h.events[0])
	require.False(t, ok)
	facts := h.handoff()
	require.Len(t, facts, 2)
	require.Equal(t, "old", facts[0].JobID)
	require.Equal(t, new(23), facts[0].Exit)
	require.Equal(t, "/old", facts[0].Directory)
	require.Equal(t, "new", facts[1].JobID)
	require.Equal(t, new(24), facts[1].Exit)
	require.Equal(t, uint64(8), facts[1].Sequence)

	// A corrupt journal can claim two matching starts in the same response.
	// Reject both ambiguous starts without invalidating the earlier exit.
	start(7, "duplicate")
	facts = h.handoff()
	require.Len(t, facts, 1)
	require.Equal(t, "old", facts[0].JobID)
}
