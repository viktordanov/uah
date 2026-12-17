package perf

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/home"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/testing/fakellm"
)

// Run these controls separately from the CLI suite, from the repository root.
// Each observation uses a new disposable home and local server.
//
//	go test ./tools/perf/perf -run '^$' -bench '^BenchmarkRuntime' -benchmem -benchtime=1x -count=5
func isolateFixture(b testing.TB) {
	b.Helper()
	for _, k := range append([]string{"HOME", "UAH_HOME", "CODEX_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "OPENAI_API_KEY", "SHELL"}, home.Variables...) {
		b.Setenv(k, "") // restore the caller's environment after Record and NewEnv
	}
}

// BenchmarkRuntimeResume times opening a saved session through the end
// of the next turn. submit-ms/op ends at the first request. The server
// reads the body but skips parsing. The three long histories share a
// template and the same recent command. Replay keeps the saved summary
// but discards its checkpoint. Single has one run with a 2 MiB answer.
func BenchmarkRuntimeResume(b *testing.B) {
	isolateFixture(b)
	tmpl, err := Record(b.Context(), b.TempDir())
	require.NoError(b, err)
	for _, tc := range []resumeCase{
		{name: "short", size: Small},
		{name: "single", single: true},
		{name: "long", size: Large},
		{name: "compacted", size: Large, compact: true},
		{name: "replay", size: Large, compact: true, replay: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			var open, first time.Duration
			var sent, logged int64
			for b.Loop() {
				b.StopTimer()
				e, err := NewEnv(b.TempDir())
				require.NoError(b, err)
				e.LLM.Light = true
				id := tc.prepare(b, e, tmpl)
				logged += logSize(b, sessionFile(e, id))
				requests := len(e.LLM.Arrivals())
				runtime.GC()

				b.StartTimer()
				start := time.Now()
				s, _, err := e.Open(b.Context(), id, true)
				submit := time.Now()
				if err == nil {
					_, err = Turn(s, "Where were we?")
				}
				b.StopTimer()

				require.NoError(b, err)
				require.NoError(b, s.Close())
				arrivals := e.LLM.Arrivals()
				require.Len(b, arrivals, requests+1)
				r := arrivals[requests]
				open += submit.Sub(start)
				first += r.At.Sub(submit)
				sent += int64(r.Bytes)
				e.Close()
				require.NoError(b, os.RemoveAll(e.Root))
				b.StartTimer()
			}
			b.ReportMetric(ms(open)/float64(b.N), "open-ms/op")
			b.ReportMetric(ms(first)/float64(b.N), "submit-ms/op")
			b.ReportMetric(float64(sent)/float64(b.N), "request-B/op")
			b.ReportMetric(float64(logged)/float64(b.N), "log-B/op")
		})
	}
}

type resumeCase struct {
	name                    string
	size                    Size
	single, compact, replay bool
}

func (tc resumeCase) prepare(b *testing.B, e *Env, tmpl *Template) string {
	b.Helper()
	if tc.single {
		s, _, err := e.Open(b.Context(), "", true)
		require.NoError(b, err)
		e.LLM.Script(fakellm.Reply{Text: strings.Repeat("0123456789abcdef", 1<<17)})
		_, err = Turn(s, "Show the complete log.")
		require.NoError(b, err)
		id := s.ID()
		require.NoError(b, s.Close())
		require.Greater(b, logSize(b, sessionFile(e, id)), int64(2<<20))

		return id
	}
	fx, err := tmpl.Build(e, tc.size)
	require.NoError(b, err)
	s, _, err := e.Open(b.Context(), fx.SessionID, true)
	require.NoError(b, err)
	if tc.compact {
		require.NoError(b, s.Compact())
		e.LLM.Script(fakellm.Reply{Compaction: "SAVED-CONTEXT"})
	}
	e.LLM.Script(fakellm.Reply{Commands: []string{"cat internal/server/handler.go"}}, fakellm.Reply{Text: "Checked."})
	_, err = Turn(s, "Read the handler again.")
	require.NoError(b, err)
	require.NoError(b, s.Close())
	if tc.compact {
		dir := filepath.Join(e.Home, "sessions")
		records, bad, err := compaction.OpenLog(dir, fx.SessionID).Records()
		require.NoError(b, err)
		require.Zero(b, bad)
		require.Len(b, records, 1)
		require.Contains(b, string(records[0].Remote), "SAVED-CONTEXT")
		side := filepath.Join(dir, fx.SessionID+".checkpoint.json")
		require.FileExists(b, side)
		if tc.replay {
			require.NoError(b, os.Remove(side))
		}
	}

	return fx.SessionID
}

const probeCommand = "printf control-output"

// BenchmarkRuntimeCommands starts from a warm session each time. The
// fixed overhead of one turn is shared by all commands in the reply.
func BenchmarkRuntimeCommands(b *testing.B) {
	isolateFixture(b)
	for _, count := range []int{1, 8} {
		b.Run(fmt.Sprintf("calls=%d", count), func(b *testing.B) {
			cmds := make([]string, count)
			for i := range cmds {
				cmds[i] = probeCommand
			}
			var cpu, child, tools, delivery time.Duration
			var logBytes, syncs int64
			var rows int
			for b.Loop() {
				b.StopTimer()
				e, err := NewEnv(b.TempDir())
				require.NoError(b, err)
				if e.Yolo {
					e.Close()
					b.Skip("workspace-write sandbox unavailable")
				}
				s, _, err := e.Open(b.Context(), "", true)
				require.NoError(b, err)
				_, err = Turn(s, "Ready?")
				require.NoError(b, err)
				e.LLM.Script(fakellm.Reply{Commands: cmds}, fakellm.Reply{Text: "Done."})
				file := sessionFile(e, s.ID())
				size := logSize(b, file)
				records := lineCount(file)
				runtime.GC()
				synced := embedded.SessionSyncs()
				before := readCounters()

				b.StartTimer()
				events, err := Turn(s, "Run the checks.")
				b.StopTimer()

				after := readCounters()
				require.NoError(b, err)
				cpu += after.cpu - before.cpu
				child += after.childCPU - before.childCPU
				syncs += embedded.SessionSyncs() - synced
				logBytes += logSize(b, file) - size
				rows += lineCount(file) - records
				requests := e.LLM.Requests()
				require.Len(b, requests, 3)
				require.Len(b, requests[2].ToolOutputs, count)
				for _, output := range requests[2].ToolOutputs {
					require.Contains(b, output, "control-output")
				}
				start, end := toolSpan(b, events, count)
				tools += end.Sub(start)
				delivery += e.LLM.Arrivals()[2].At.Sub(end)
				require.NoError(b, s.Close())
				e.Close()
				b.StartTimer()
			}
			calls := float64(count * b.N)
			b.ReportMetric(ms(cpu)/calls, "cpu-ms/cmd")
			b.ReportMetric(ms(child)/calls, "child-cpu-ms/cmd")
			b.ReportMetric(float64(logBytes)/calls, "log-B/cmd")
			b.ReportMetric(float64(rows)/calls, "records/cmd")
			b.ReportMetric(float64(syncs)/calls, "syncs/cmd")
			b.ReportMetric(ms(b.Elapsed())/calls, "wall-ms/cmd")
			b.ReportMetric(ms(tools)/float64(b.N), "tools-ms/op")
			b.ReportMetric(ms(delivery)/float64(b.N), "delivery-ms/op")
		})
	}
}

// Tool calls can overlap. Count their elapsed span once. Delivery runs
// from the last finish to the model's receipt of the next request.
func toolSpan(b *testing.B, events []core.Event, count int) (start, end time.Time) {
	b.Helper()
	finished := 0
	for _, ev := range events {
		switch v := ev.(type) {
		case core.ToolStarted:
			if start.IsZero() || v.At.Before(start) {
				start = v.At
			}
		case core.ToolFinished:
			require.True(b, v.OK, "shell did not succeed: %s", v.Detail)
			finished++
			if v.At.After(end) {
				end = v.At
			}
		}
	}
	require.Equal(b, count, finished)
	require.NotZero(b, start)

	return start, end
}

func logSize(b *testing.B, path string) int64 {
	b.Helper()
	info, err := os.Stat(path)
	require.NoError(b, err)

	return info.Size()
}

// BenchmarkRuntimeLaunch isolates the cost of a single wrapped shell
// invocation without model calls, session writes or tool dispatch.
func BenchmarkRuntimeLaunch(b *testing.B) {
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: b.TempDir(), TempDir: b.TempDir()}
	if !Sandboxed(p.Workspace) {
		b.Skip("workspace-write sandbox unavailable")
	}
	shell, err := sandbox.Shell(b.TempDir(), p, sandbox.EnvPolicy{}, "/bin/sh")
	require.NoError(b, err)
	for b.Loop() {
		cmd := exec.CommandContext(b.Context(), shell, "-c", probeCommand)
		cmd.Dir = p.Workspace
		cmd.Env = []string{"HOME=" + p.Workspace, "PATH=/usr/bin:/bin"}
		if err := cmd.Run(); err != nil {
			b.Fatal(err)
		}
	}
}
