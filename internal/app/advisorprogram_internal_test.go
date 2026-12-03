package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/sandbox"
)

// TestCheckAdvisorProgram: an advisor program the agent's commands could
// change turns the command backend off with a notice, by path, found in
// PATH, or through a link the agent could change, whatever mode the
// session starts in; one outside keeps the command as configured, for
// each call to find; a missing one (the other notice's) too; an advisor
// that is off is left as it is.
func TestCheckAdvisorProgram(t *testing.T) {
	ws := t.TempDir()
	bin := filepath.Join(ws, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	script := filepath.Join(bin, "my-advisor")
	require.NoError(t, os.WriteFile(script, []byte("#!/bin/sh\necho advice\n"), 0o700))
	other := t.TempDir()
	policy := func(mode sandbox.Mode, roots ...string) sandbox.Policy {
		return sandbox.Policy{Mode: mode, Workspace: ws, WritableRoots: roots}
	}
	cmd := func(argv ...string) embedded.Advisor { return embedded.Advisor{Command: argv} }
	check := func(a embedded.Advisor, p sandbox.Policy) error {
		checked, refused := checkAdvisorProgram(a, p)
		if refused != "" {
			if checked.Command != nil {
				return errors.New("refused, but the command stays")
			}

			return errors.New(refused)
		}

		return nil
	}

	for _, mode := range []sandbox.Mode{sandbox.WorkspaceWrite, sandbox.ReadOnly, sandbox.FullAccess} {
		err := check(cmd(script), policy(mode))
		require.Error(t, err, mode)
		assert.Contains(t, err.Error(), "is where the agent's commands can write")
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	require.Error(t, check(cmd("my-advisor"), policy(sandbox.WorkspaceWrite)), "found in PATH, in the workspace")
	temp := filepath.Join(other, "advise.sh") // under TMPDIR, which sandboxed commands write
	require.NoError(t, os.WriteFile(temp, []byte("#!/bin/sh\n"), 0o700))
	require.Error(t, check(cmd(temp), policy(sandbox.WorkspaceWrite)), "in the temporary directory")

	require.NoError(t, check(cmd("/bin/sh", filepath.Join(ws, "x.sh")), policy(sandbox.WorkspaceWrite)), "only the program is checked")
	require.NoError(t, check(cmd("/usr/bin/env"), policy(sandbox.WorkspaceWrite)))
	require.NoError(t, os.Symlink("/usr/bin", filepath.Join(ws, "tools")))
	linked, refused := checkAdvisorProgram(cmd(filepath.Join(ws, "tools", "env")), policy(sandbox.WorkspaceWrite))
	assert.Contains(t, refused, filepath.Join(ws, "tools", "env")+" is where the agent's commands can write", "the link in the workspace picks the program")
	assert.Nil(t, linked.Command)
	assert.Equal(t, "its program, "+filepath.Join(ws, "tools", "env")+", is where the agent's commands can write", linked.Refused, "for /advisor")

	t.Setenv("PATH", "/usr/bin:/bin")
	pinned, refused := checkAdvisorProgram(cmd("env", "-u", "X", "claude"), policy(sandbox.WorkspaceWrite))
	require.Empty(t, refused)
	assert.Equal(t, []string{"env", "-u", "X", "claude"}, pinned.Command, "the name the command sees stays")
	missing, refused := checkAdvisorProgram(cmd("no-such-advisor-program"), policy(sandbox.WorkspaceWrite))
	require.Empty(t, refused)
	assert.Equal(t, []string{"no-such-advisor-program"}, missing.Command)
	require.NoError(t, check(embedded.Advisor{Command: []string{script}, Off: true}, policy(sandbox.WorkspaceWrite)))
	require.NoError(t, check(embedded.Advisor{Model: "m"}, policy(sandbox.WorkspaceWrite)))
}
