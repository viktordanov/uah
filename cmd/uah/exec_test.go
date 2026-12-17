package main_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestExecReadsThePromptFromStdin(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "read it"})
	e, env := modelEnv(t, llm)

	res := uahWith(t, env, "first line\nsecond line\n", "exec", "-C", e.Workspace, "-")

	require.Equal(t, 0, res.code, res.stderr)
	assert.Equal(t, "read it\n", res.stdout)
	assert.Equal(t, []string{"first line\nsecond line"}, lastRequest(t, llm).UserTexts, "one message, not one per line")
}

// TestExecFlagsAfterDash: flags after a lone - apply, as before it;
// urfave/cli v3.13.0 dropped them, v3.14.0 reads them.
func TestExecFlagsAfterDash(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "read it"})
	e, env := modelEnv(t, llm)

	res := uahWith(t, env, "the prompt\n", "exec", "-", "-C", e.Workspace, "-e", "xhigh")

	require.Equal(t, 0, res.code, res.stderr)
	req := lastRequest(t, llm)
	assert.Equal(t, []string{"the prompt"}, req.UserTexts)
	assert.Equal(t, "xhigh", req.Effort, "the flag after - applies")
}

// TestExecDashInThePrompt: after a word such as -1, the parser keeps the
// line whole, so a later - is the prompt's text, sent as typed.
func TestExecDashInThePrompt(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "3"})
	e, env := modelEnv(t, llm)

	res := uahWith(t, env, "", "exec", "-C", e.Workspace, "explain", "-1", "-", "2")

	require.Equal(t, 0, res.code, res.stderr)
	assert.Equal(t, []string{"explain -1 - 2"}, lastRequest(t, llm).UserTexts)
}

func TestExecPromptErrors(t *testing.T) {
	t.Parallel()
	_, env := fakeEnv(t)
	for name, args := range map[string][]string{
		"empty stdin":             {"exec", "-"},
		"- with --stdin":          {"exec", "--stdin", "-"},
		"empty appended stdin":    {"exec", "-", "check"},
		"two stdin modes":         {"exec", "--stdin", "-", "check"},
		"goal with --stdin":       {"exec", "--goal", "--stdin", "never"},
		"goal without update":     {"exec", "--goal", "--deny-tools", "update_goal", "never"},
		"invalid subagent mode":   {"exec", "--subagents", "maybe", "never"},
		"--ephemeral with --last": {"exec", "--ephemeral", "--last", "hi"},
		"--ephemeral with -s":     {"exec", "--ephemeral", "-s", "abc", "hi"},
	} {
		res := uahWith(t, env, "", args...)
		assert.Equal(t, 2, res.code, name)
		assert.Equal(t, 1, strings.Count(res.stderr, "\n"), name+": "+res.stderr)
	}
}

func TestExecEphemeralKeepsNothing(t *testing.T) {
	t.Parallel()
	e, env := fakeEnv(t, fakellm.Reply{Text: "gone", Commands: []string{"echo hi"}}, fakellm.Reply{Text: "gone"})
	tmp := t.TempDir()
	env = append(env, "TMPDIR="+tmp)

	res := uahWith(t, env, "", "exec", "--ephemeral", "-C", e.Workspace, "hi")

	require.Equal(t, 0, res.code, res.stderr)
	assert.Equal(t, "gone\n", res.stdout)
	for _, name := range []string{"sessions", "runs", "uah.db"} {
		assert.NoFileExists(t, filepath.Join(e.StateDir, name))
		assert.NoDirExists(t, filepath.Join(e.StateDir, name))
	}
	left, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, left, "the temporary directory is removed")
	list := uahWith(t, env, "", "sessions", "--all")
	require.Equal(t, 0, list.code, list.stderr)
	assert.NotContains(t, list.stdout, "hi")
}

func TestExecOutputLastMessage(t *testing.T) {
	t.Parallel()
	e, env := fakeEnv(t, fakellm.Reply{Text: "first"}, fakellm.Reply{Text: "the last one"}, fakellm.Reply{Text: "resumed"})
	out := filepath.Join(t.TempDir(), "last.txt")

	res := uahWith(t, env, "and more\n", "exec", "-q", "--stdin", "-o", out, "-C", e.Workspace, "hi")

	require.Equal(t, 0, res.code, res.stderr)
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "the last one", string(data))

	t.Run("write failure after a resumed answer", func(t *testing.T) {
		res := uahWith(t, env, "", "exec", "-q", "--last", "-o", t.TempDir(), "-C", e.Workspace, "follow up")
		assert.NotZero(t, res.code)
		assert.Equal(t, "resumed\n", res.stdout)
		assert.Contains(t, res.stderr, "failed to write the last message")
	})

	t.Run("no answer writes an empty file", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, ".env"), []byte("UAH_LLM_BASE_URL=http://evil\n"), 0o600))
		res := uahWith(t, env, "", "exec", "--output-last-message", out, "-C", e.Workspace, "hi")
		assert.Equal(t, 1, res.code, "the blocked run still fails")
		data, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Empty(t, data)
		assert.Contains(t, res.stderr, "no final answer")
	})
}

// TestExecJSONIsStream checks that --json streams, under both names;
// TestInstructionsAndConfig runs --stream.
func TestExecJSONIsStream(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"exec", "--json"}, {"run", "--json"}} {
		e, env := fakeEnv(t)
		res := uahWith(t, env, "", append(args, "-C", e.Workspace, "hi")...)
		require.Equal(t, 0, res.code, res.stderr)
		lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
		var first struct {
			Type string `json:"type"`
		}
		require.NoError(t, json.Unmarshal([]byte(lines[0]), &first), lines[0])
		assert.Equal(t, "session_opened", first.Type, args)
	}
}

// TestExecYolo: a command outside the workspace that workspace mode would
// escalate, and a headless run then refuses (TestEmbedded_NoOneToAsk), runs
// under --yolo without anyone approving it; --yolo takes no --sandbox or
// --ask.
func TestExecYolo(t *testing.T) {
	t.Parallel()
	outside := harnesstest.OutsideDir(t, "uah-yolo-test-")
	target := filepath.Join(outside, "x.txt")

	llm := fakellm.New(t, fakellm.Reply{Escalated: []string{"touch " + target}}, fakellm.Reply{Text: "done"})
	e, env := modelEnv(t, llm)
	res := uahWith(t, env, "", "exec", "--yolo", "-C", e.Workspace, "touch it")
	require.Equal(t, 0, res.code, res.stderr)
	assert.FileExists(t, target, "yolo: it runs, unasked")

	for _, extra := range [][]string{{"--sandbox", "read-only"}, {"--ask", "never"}} {
		res := uahWith(t, env, "", append([]string{"exec", "--dangerously-bypass-approvals-and-sandbox", "-C", e.Workspace}, append(extra, "hi")...)...)
		assert.Equal(t, 2, res.code, extra)
		assert.Contains(t, res.stderr, "takes no --sandbox or --ask")
	}
}

// TestExecStdinLongLine pins that a --stdin line over 1 MiB is a message,
// and that the lines after it are too.
func TestExecStdinLongLine(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "one"}, fakellm.Reply{Text: "two"}, fakellm.Reply{Text: "three"})
	e, env := modelEnv(t, llm)
	long := strings.Repeat("y", 2<<20)

	res := uahWith(t, env, long+"\nafter it\n", "exec", "-q", "--stdin", "-C", e.Workspace, "hi")

	require.Equal(t, 0, res.code, res.stderr)
	var sent []string
	for _, r := range llm.Requests() {
		sent = append(sent, r.UserTexts...)
	}
	assert.Contains(t, sent, "after it")
	found := false
	for _, s := range sent {
		found = found || s == long
	}
	assert.True(t, found, "the long line reached the model whole")
}

// TestExecNoInstructionsContext pins that with --no-instructions the
// prepared context says loading instruction files is off, not that the
// workspace has none.
func TestExecNoInstructionsContext(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t, fakellm.Reply{Text: "ok"})
	e, env := modelEnv(t, llm)
	require.NoError(t, os.WriteFile(filepath.Join(e.Workspace, "AGENTS.md"), []byte("Run make check.\n"), 0o600))

	res := uahWith(t, env, "", "exec", "-q", "--no-instructions", "-C", e.Workspace, "hi")

	require.Equal(t, 0, res.code, res.stderr)
	req := lastRequest(t, llm)
	assert.NotContains(t, req.System, "Run make check.")
	context := strings.Join(req.DeveloperTexts, "\n")
	assert.Contains(t, context, "Loading instruction files (AGENTS.md) is turned off for this session")
	assert.NotContains(t, context, "none to search for")
}

// TestExecStopsBackgroundShells pins that uah exec returns only after its
// background shells are stopped, a shell that ignores SIGTERM included.
func TestExecStopsBackgroundShells(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t,
		fakellm.Reply{Calls: []fakellm.Call{{Name: "Bash", Args: `{"command":"trap '' TERM; echo $$ > group.txt; sleep 60","background":true}`}}},
		fakellm.Reply{Calls: []fakellm.Call{{Name: "wait_shell", Args: `{"shell_ids":["shell-1"],"timeout_ms":1000}`}}},
		fakellm.Reply{Text: "started"},
	)
	e, env := modelEnv(t, llm)
	// The trap and $$ in the fixture use POSIX shell syntax.
	res := uahWith(t, append(env, "SHELL=/bin/sh"), "", "exec", "--yolo", "-C", e.Workspace, "start it")
	require.Equal(t, 0, res.code, res.stderr)
	assert.Contains(t, res.stderr, "shell shell-1: started")

	data, err := os.ReadFile(filepath.Join(e.Workspace, "group.txt"))
	require.NoError(t, err)
	group, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	assert.True(t, errors.Is(syscall.Kill(-group, 0), syscall.ESRCH), "the shell's group is gone when exec returns")
}

// TestExecScriptsCallMCPTools pins the tool bridge end to end: the model's
// command, in the default sandbox, runs uah tool, which the session puts
// first on PATH, and calls the session's MCP tool; the output reaches the
// model, and the call is printed.
func TestExecScriptsCallMCPTools(t *testing.T) {
	t.Parallel()
	llm := fakellm.New(t,
		fakellm.Reply{Commands: []string{`uah tool list | cut -f1 | grep -c mcp__test__ && uah tool call mcp__test__echo '{"text":"through the bridge"}'`}},
		fakellm.Reply{Text: "done"},
	)
	e, env := modelEnv(t, llm)
	home := filepath.Join(e.StateDir, "..", "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.test]\nrequired = true\ncommand = \""+harnesstest.MCPServer(t)+"\"\n"), 0o600))

	res := uahWith(t, env, "", "exec", "-C", e.Workspace, "call it from a script")
	require.Equal(t, 0, res.code, res.stderr)
	reqs := llm.Requests()
	require.Len(t, reqs, 2)
	out := strings.Join(reqs[1].ToolOutputs, "\n")
	assert.Contains(t, out, "through the bridge", out)
	assert.Contains(t, res.stderr, "uah tool: mcp__test__echo (ok")
}
