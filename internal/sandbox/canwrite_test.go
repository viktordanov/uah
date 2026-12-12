package sandbox_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/testing/harnesstest"
)

func TestPolicy_CanWrite(t *testing.T) {
	ws := t.TempDir()
	extra := t.TempDir()
	// HOME can itself be under the writable temporary directory. This
	// target is never created and lies outside all temporary roots.
	outside := filepath.Join("/usr", "uah-canwrite-never-created", "x.txt")
	link := filepath.Join(ws, "out")
	require.NoError(t, os.Symlink(filepath.Dir(outside), link))

	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws, WritableRoots: []string{extra}}
	assert.True(t, p.CanWrite(filepath.Join(ws, "a/b.txt")), "a new file in the workspace")
	assert.True(t, p.CanWrite(filepath.Join(extra, "c.txt")), "a writable root")
	assert.False(t, p.CanWrite(outside), "outside every root")
	assert.False(t, p.CanWrite(filepath.Join(link, "x.txt")), "a symlink out of the workspace")
	for _, name := range sandbox.ProtectedNames {
		assert.False(t, p.CanWrite(filepath.Join(ws, name, "config")), name+" stays protected")
	}

	p.Mode = sandbox.ReadOnly
	assert.False(t, p.CanWrite(filepath.Join(ws, "a.txt")))
	assert.False(t, p.CanWrite(filepath.Join(extra, "c.txt")))
	p.TempDir = t.TempDir()
	assert.True(t, p.CanWrite(filepath.Join(p.TempDir, "a.txt")), "read-only can write the temp dir")
	assert.False(t, p.CanWrite(filepath.Join(p.TempDir, ".git", "config")), "except its protected paths")
	assert.False(t, p.CanWrite(filepath.Join(ws, "a.txt")))
	p.Mode = sandbox.FullAccess
	assert.True(t, p.CanWrite(outside))
}

// TestCanWriteReadOnly checks that a ReadOnly path, such as the sandbox
// scripts' directory, stays read-only inside a writable root.
func TestCanWriteReadOnly(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	scripts := filepath.Join(ws, "home", "state", "sandbox")
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws, ReadOnly: []string{scripts}}
	assert.False(t, p.CanWrite(scripts))
	assert.False(t, p.CanWrite(filepath.Join(scripts, "sh-0123")))
	assert.True(t, p.CanWrite(filepath.Join(ws, "home", "state", "other")))

	// A writable root inside it does not open part of it again.
	inner := filepath.Join(scripts, "inner")
	require.NoError(t, os.MkdirAll(inner, 0o700))
	p.WritableRoots = []string{inner}
	assert.NotContains(t, p.Writable(), inner)
	assert.False(t, p.CanWrite(filepath.Join(inner, "x")))
	p.Mode = sandbox.FullAccess
	assert.True(t, p.CanWrite(filepath.Join(scripts, "sh-0123")), "full access has no sandbox")
}

// TestCanWriteAliases checks that another name for a protected path does
// not make it writable: a case alias, compared without case on every
// system, and, where the file system treats them as one, a name in another
// Unicode normalization, caught by the file's identity.
func TestCanWriteAliases(t *testing.T) {
	ws, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(ws, ".git"), 0o755))
	scripts := filepath.Join(ws, "home", "café", "sandbox")
	require.NoError(t, os.MkdirAll(scripts, 0o700))
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws, ReadOnly: []string{scripts}}

	assert.False(t, p.CanWrite(filepath.Join(ws, ".GIT", "hooks", "pre-commit")))
	assert.False(t, p.CanWrite(filepath.Join(ws, ".Uah", "config.toml")), "a protected name that does not exist yet")
	assert.False(t, p.CanWrite(filepath.Join(ws, "home", "café", "SANDBOX", "sh-0123")))
	assert.True(t, p.CanWrite(filepath.Join(ws, ".github", "x")))
	alias := filepath.Join(ws, "home", "caf\u00e9", "SANDBOX")
	p.WritableRoots = []string{alias}
	assert.NotContains(t, p.Writable(), alias, "a root naming a ReadOnly path in another case is dropped")
	p.WritableRoots = nil

	nfd := filepath.Join(ws, "home", "café", "sandbox")
	if _, err := os.Stat(nfd); err != nil {
		t.Skip("this file system tells normalizations apart")
	}
	assert.False(t, p.CanWrite(filepath.Join(nfd, "sh-0123")), "the same directory under another normalization")
}

// TestPolicy_Changeable: a file a sandboxed command could change or swap:
// in the workspace, or reached through a link in it, also to a directory
// outside; one outside every writable root is not.
func TestPolicy_Changeable(t *testing.T) {
	ws := t.TempDir()
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws}
	require.NoError(t, os.Symlink("/usr/bin", filepath.Join(ws, "tools")))

	assert.True(t, p.Changeable(filepath.Join(ws, "prog")))
	assert.True(t, p.Changeable(filepath.Join(ws, "tools", "env")), "the link is the workspace's")
	assert.False(t, p.Changeable("/usr/bin/env"))
	assert.True(t, sandbox.Policy{Mode: sandbox.FullAccess}.Changeable("/usr/bin/env"), "with no sandbox, anything")
}

// TestPolicy_ChangeableProgram: a program outside the sandbox's reach is
// not changeable, but one reached through a link in the middle of a chain
// that a command could point elsewhere is, as is one under a directory
// whose names cannot be listed, which Changeable alone cannot tell.
func TestPolicy_ChangeableProgram(t *testing.T) {
	ws, outside := t.TempDir(), harnesstest.OutsideDir(t, "uah-program-")
	p := sandbox.Policy{Mode: sandbox.WorkspaceWrite, Workspace: ws}
	prog := filepath.Join(outside, "advise")
	require.NoError(t, os.WriteFile(prog, []byte("#!/bin/sh\n"), 0o700))
	_, changeable := p.ChangeableProgram(prog)
	assert.False(t, changeable)

	direct := filepath.Join(outside, "direct")
	require.NoError(t, os.Symlink(prog, direct))
	_, changeable = p.ChangeableProgram(direct)
	assert.False(t, changeable, "a link outside to a program outside")

	middle := filepath.Join(ws, "middle") // the workspace's link, in the middle
	require.NoError(t, os.Symlink(prog, middle))
	chain := filepath.Join(outside, "chain")
	require.NoError(t, os.Symlink(middle, chain))
	assert.False(t, p.Changeable(chain), "Changeable alone sees the path and its directories")
	assert.False(t, p.Changeable(sandbox.ResolvePath(chain)), "and the program at the end")
	at, changeable := p.ChangeableProgram(chain)
	assert.True(t, changeable, "a command could point the middle link elsewhere")
	assert.Equal(t, middle, at)

	hidden := filepath.Join(outside, "hidden")
	require.NoError(t, os.MkdirAll(filepath.Join(hidden, "bin"), 0o700))
	inner := filepath.Join(hidden, "bin", "advise")
	require.NoError(t, os.WriteFile(inner, []byte("#!/bin/sh\n"), 0o700))
	require.NoError(t, os.Chmod(hidden, 0o100)) // traverse, not list
	t.Cleanup(func() { _ = os.Chmod(hidden, 0o700) })
	if _, ok := sandbox.Canonical(inner); ok {
		t.Skip("this user can list a directory without read permission")
	}
	_, changeable = p.ChangeableProgram(inner)
	assert.True(t, changeable, "a path whose spelling is unknown")

	_, changeable = sandbox.Policy{Mode: sandbox.FullAccess}.ChangeableProgram(prog)
	assert.True(t, changeable, "with no sandbox, anything")
}
