package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/goal"
	"github.com/viktordanov/uah/internal/session"
)

// TestReadLines pins that a line of any length is a message, that line
// endings go, and that a read error is reported after the lines before it,
// not taken for the end of stdin.
func TestReadLines(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 3<<20)
	var got []stdinLine
	for l := range readLines(strings.NewReader("first\r\n" + long + "\nlast")) {
		got = append(got, l)
	}
	require.Len(t, got, 3)
	assert.Equal(t, "first", got[0].text)
	assert.Len(t, got[1].text, len(long), "a line over the old 1 MiB limit is whole")
	assert.Equal(t, stdinLine{text: "last"}, got[2], "a last line without a newline")

	broken := errors.New("broken pipe")
	got = nil
	for l := range readLines(io.MultiReader(strings.NewReader("one\n"), iotest.ErrReader(broken))) {
		got = append(got, l)
	}
	assert.Equal(t, []stdinLine{{text: "one"}, {err: broken}}, got)
}

// TestRunOutputFailures pins that work which fails after a run answered
// fails the command, and that the earlier answer is not the last message.
func TestRunOutputFailures(t *testing.T) {
	t.Parallel()
	ok := core.RunFinished{Result: core.Result{Status: core.StatusOK, Answer: "old answer"}}
	for name, failure := range map[string][]core.Event{
		"a run does not start": {
			session.InputFailed{IDs: []string{"2"}, Reason: "failed to open the session"},
			session.Notice{Level: session.LevelError, Message: "failed to open the session"},
		},
		"a run ends in an error":      {session.Notice{Level: session.LevelError, Message: "the runner failed"}},
		"a hook blocks a message":     {session.InputFailed{IDs: []string{"2"}, Reason: "blocked by a UserPromptSubmit hook: no"}},
		"stdin cannot be read (fail)": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var stdout bytes.Buffer
			o := runOutput{stdout: &stdout, lastFile: "answer"}
			o.handle(ok)
			for _, e := range failure {
				o.handle(e)
			}
			if failure == nil {
				o.fail("failed to read stdin: broken pipe")
			}
			o.handle(session.Idle{At: time.Now()})

			assert.Empty(t, o.lastAnswer, "no answer for -o")
			err := o.exit(false)
			var exit cli.ExitCoder
			require.ErrorAs(t, err, &exit)
			assert.Equal(t, exitFailed, exit.ExitCode())
			assert.NotEmpty(t, err.Error(), "--quiet still says why")
			assert.Equal(t, "old answer\n", stdout.String())
		})
	}

	t.Run("a later answer is the last message, and the failure stays", func(t *testing.T) {
		t.Parallel()
		o := runOutput{stdout: io.Discard, lastFile: "answer", progress: newPrinter(io.Discard, false)}
		o.handle(ok)
		o.handle(session.InputFailed{IDs: []string{"2"}, Reason: "failed"})
		o.handle(core.RunFinished{Result: core.Result{Status: core.StatusOK, Answer: "new answer"}})
		assert.Equal(t, "new answer", o.lastAnswer)
		var exit cli.ExitCoder
		require.ErrorAs(t, o.exit(false), &exit)
		assert.Equal(t, exitFailed, exit.ExitCode())
		assert.Empty(t, exit.Error(), "the progress lines already said why")
	})

	t.Run("the disk limit keeps its exit code", func(t *testing.T) {
		t.Parallel()
		o := runOutput{stdout: io.Discard, lastFile: "answer"}
		o.handle(core.RunFinished{Result: core.Result{Status: core.StatusDiskLimit}})
		o.handle(session.InputFailed{IDs: []string{"2"}, Reason: "the run ended (disk_limit) before the runner accepted them"})
		var exit cli.ExitCoder
		require.ErrorAs(t, o.exit(false), &exit)
		assert.Equal(t, exitDiskLimit, exit.ExitCode())
		assert.Empty(t, o.lastAnswer)
	})

	t.Run("an interrupt still wins", func(t *testing.T) {
		t.Parallel()
		o := runOutput{stdout: io.Discard}
		o.fail("failed")
		var exit cli.ExitCoder
		require.ErrorAs(t, o.exit(true), &exit)
		assert.Equal(t, exitInterrupt, exit.ExitCode())
	})
}

// TestRunOutputJSONFailure pins that a failure of the command itself is a
// JSON event with --json.
func TestRunOutputJSONFailure(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	o := runOutput{stdout: &stdout, jsonl: newJSONLWriter(&stdout)}
	o.fail("failed to read stdin: broken pipe")
	assert.Contains(t, stdout.String(), "failed to read stdin: broken pipe")
	assert.Contains(t, stdout.String(), `"error"`)
}

func TestRunOutputKeepsOnlyNeededAnswers(t *testing.T) {
	t.Parallel()
	done := core.RunFinished{Result: core.Result{Status: core.StatusOK, Answer: "done"}}
	var empty runOutput
	require.NoError(t, empty.exit(false))
	empty.handle(core.RunFinished{})
	require.Error(t, empty.exit(false), "a missing status on a finished run is a failure")

	var stdout bytes.Buffer
	ordinary := runOutput{stdout: &stdout}
	ordinary.handle(done)
	assert.Equal(t, "done\n", stdout.String())
	assert.Empty(t, ordinary.lastAnswer)
	require.NoError(t, ordinary.exit(false))
	stream := runOutput{jsonl: newJSONLWriter(io.Discard), goalID: "g", goalStatus: goal.StatusComplete}
	stream.handle(done)
	assert.Empty(t, stream.lastAnswer)
	require.NoError(t, stream.exit(false))

	// A completed goal must still make it to -o after a broken pipe.
	reader, writer := io.Pipe()
	require.NoError(t, reader.Close())
	defer writer.Close()
	o := runOutput{stdout: writer, goalID: "g", goalStatus: goal.StatusComplete, lastFile: filepath.Join(t.TempDir(), "answer")}
	o.handle(done)
	err := o.exit(false)
	err = writeLastMessage(o.lastFile, o.lastAnswer, io.Discard, err)
	require.ErrorIs(t, err, io.ErrClosedPipe)
	answer, err := os.ReadFile(o.lastFile)
	require.NoError(t, err)
	assert.Equal(t, "done", string(answer))

	interrupted := runOutput{stdout: io.Discard, goalID: "g", lastFile: o.lastFile}
	interrupted.handle(done)
	require.Error(t, interrupted.exit(true))
	assert.Empty(t, interrupted.lastAnswer)
}

func TestWriteLastMessageFailure(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	require.ErrorContains(t, writeLastMessage(path, "done", io.Discard, nil), "failed to write the last message")
	prior := errors.New("run failed")
	require.ErrorIs(t, writeLastMessage(path, "done", io.Discard, prior), prior)
}
