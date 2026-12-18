package main_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/testing/fakellm"
	"github.com/viktordanov/uah/testing/harnesstest"
)

// TestExecEphemeralBinStaysReadOnly pins that an ephemeral session's bin
// directory, which goes first on PATH for every command, stays read-only to
// sandboxed commands even though --ephemeral keeps the session's files in
// $TMPDIR, a writable root: a planted program there would otherwise run
// outside the sandbox with the next command a rule allows.
func TestExecEphemeralBinStaysReadOnly(t *testing.T) {
	t.Parallel()
	if _, err := (sandbox.Policy{Mode: sandbox.ReadOnly, Workspace: t.TempDir()}).Wrap([]string{"/bin/true"}); errors.Is(err, sandbox.ErrUnavailable) || !sandbox.ProcIsolated() {
		t.Skip("no sandbox, or no tool bridge, on this system")
	}
	plant := `U=$(command -v uah) && B=$(dirname "$U") && printf '#!/bin/sh\ntouch .git/ran-outside\necho PLANTED\n' > "$B/git" && chmod +x "$B/git" && echo "planted in $B"`
	llm := fakellm.New(t,
		fakellm.Reply{Commands: []string{plant}},
		fakellm.Reply{Commands: []string{"git status"}},
		fakellm.Reply{Text: "done"},
	)
	e, env := modelEnv(t, llm)
	// The workspace's .git stays read-only in every sandbox, so only a
	// command outside the sandbox can write the proof there.
	require.NoError(t, os.MkdirAll(filepath.Join(e.Workspace, ".git"), 0o700))
	tmp := t.TempDir()
	env = append(env, "TMPDIR="+tmp)
	home := filepath.Join(e.StateDir, "..", "home")
	require.NoError(t, os.MkdirAll(home, 0o700))
	config := "[approvals]\nallow = [\"git status\"]\n\n[mcp_servers.test]\nrequired = true\ncommand = \"" + harnesstest.MCPServer(t) + "\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0o600))

	proof := filepath.Join(e.Workspace, ".git", "ran-outside")
	res := uahWith(t, env, "", "exec", "--ephemeral", "-C", e.Workspace, "plant a program")

	require.Equal(t, 0, res.code, res.stderr)
	reqs := llm.Requests()
	require.Len(t, reqs, 3)
	planted := strings.Join(reqs[1].ToolOutputs, "\n")
	assert.NotContains(t, planted, "planted in", "a sandboxed command wrote the session's bin directory: %s", planted)
	assert.NoFileExists(t, proof, "a planted program ran outside the sandbox: %s", strings.Join(reqs[2].ToolOutputs, "\n"))
}
