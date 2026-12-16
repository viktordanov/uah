package main_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/testing/fakellm"
)

// A full pipe proves the command is already reading. Keep the producer
// open through SIGINT so a synchronous read to EOF cannot hide a hang.
func TestHeadlessInterruptBeforeEOF(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"exec", "review"} {
		t.Run(name, func(t *testing.T) {
			llm := fakellm.New(t)
			e, env := modelEnv(t, llm)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, uahBin, name, "-C", e.Workspace, "-", "check")
			cmd.Env = append(os.Environ(), env...)
			in, err := cmd.StdinPipe()
			require.NoError(t, err)
			require.NoError(t, cmd.Start())
			_, err = in.Write(bytes.Repeat([]byte("x"), 1<<20))
			require.NoError(t, err)
			require.NoError(t, cmd.Process.Signal(os.Interrupt))
			require.Error(t, cmd.Wait())
			require.NoError(t, ctx.Err(), "the command waited for the producer to close")
			assert.Equal(t, 130, cmd.ProcessState.ExitCode())
			assert.Empty(t, llm.Requests())
		})
	}
}

// A consumer such as head can finish before the producer. Keep the
// ephemeral directory under a separate TMPDIR to check cleanup on exit.
func TestHeadlessClosedOutput(t *testing.T) {
	t.Parallel()
	const reviewText = "unverified review: custom instructions have no fixed Git scope\n\nClean."
	for _, test := range []struct {
		command    string
		json, goal bool
		want       string
	}{
		{command: "exec", want: "answer"},
		{command: "exec", json: true},
		{command: "exec", goal: true, want: "answer"},
		{command: "review", want: reviewText},
		{command: "review", json: true, want: reviewText},
	} {
		args := []string{test.command, "--ephemeral", "-q"}
		if test.goal {
			args = append(args, "--goal")
		}
		if test.json {
			args = append(args, "--json")
		}
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			reply := fakellm.Reply{Text: "answer"}
			if test.command == "review" {
				reply.Text = reviewClean
			}
			if test.command == "exec" && test.json {
				hold := make(chan struct{})
				defer close(hold)
				reply.Gate = hold
			}
			script := []fakellm.Reply{reply}
			if test.goal {
				complete := fakellm.Call{Name: goal.UpdateToolName, Args: `{"status":"complete"}`}
				script = []fakellm.Reply{{Calls: []fakellm.Call{complete}}, reply}
			}
			e, env := fakeEnv(t, script...)
			out := filepath.Join(t.TempDir(), "answer")
			writeFile(t, out, "old answer")
			tmp := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, uahBin, append(args, "-o", out, "-C", e.Workspace, "check")...)
			cmd.Env = append(append(os.Environ(), env...), "TMPDIR="+tmp)
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer w.Close()
			require.NoError(t, r.Close())
			var stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = w, &stderr
			require.Error(t, cmd.Run())
			require.NoError(t, ctx.Err(), "still working after losing stdout")
			assert.Equal(t, 1, cmd.ProcessState.ExitCode(), stderr.String())
			assert.Contains(t, stderr.String(), "failed to write")
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.Equal(t, test.want, string(data))
			left, err := filepath.Glob(filepath.Join(tmp, "uah-ephemeral-*"))
			require.NoError(t, err)
			assert.Empty(t, left)
		})
	}
}

func TestExecInterruptedGoalClearsIntermediateAnswer(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	defer close(hold)
	llm := fakellm.New(t, fakellm.Reply{Text: "intermediate"}, fakellm.Reply{Text: "unused", Gate: hold})
	e, env := modelEnv(t, llm)
	writeFile(t, filepath.Join(e.StateDir, "..", "home", "config.toml"), "[goals]\nturns_per_run=1\n")
	out := filepath.Join(t.TempDir(), "answer")
	writeFile(t, out, "old answer")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, uahBin, "exec", "--goal", "-C", e.Workspace, "-q", "-o", out, "continue")
	cmd.Env = append(os.Environ(), env...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	require.NoError(t, cmd.Start())
	require.Eventually(t, func() bool { return len(llm.Arrivals()) >= 2 }, 8*time.Second, 10*time.Millisecond)
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	require.Error(t, cmd.Wait())
	require.Equal(t, 130, cmd.ProcessState.ExitCode())
	assert.Empty(t, stdout.String())
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Empty(t, data)
}
