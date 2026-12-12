package embedded

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uagent/core"
	"github.com/viktordanov/uah/internal/instructions"
)

// Both the project and workspace spellings that setup trusted should
// survive approval. An include cannot choose another prefix or follow a
// new link below one of them.
func TestPreparedAbsoluteIncludes(t *testing.T) {
	t.Parallel()
	root, links := t.TempDir(), t.TempDir()
	workspace := filepath.Join(root, "work")
	projectAlias := filepath.Join(links, "project")
	alias := filepath.Join(links, "ws")
	require.NoError(t, os.MkdirAll(filepath.Join(workspace, "api"), 0700))
	require.NoError(t, os.Symlink(root, projectAlias))
	require.NoError(t, os.Symlink(workspace, alias))
	write := func(dir, file, text string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(text), 0600))
	}
	write(workspace, "policy.md", "trusted")
	write(root, "AGENTS.md", "@"+filepath.Join(projectAlias, "work", "policy.md"))
	write(workspace, "AGENTS.md", "@"+filepath.Join(alias, "policy.md"))
	write(workspace, "api/AGENTS.md", "@"+filepath.Join(alias, "policy.md"))
	w := wiring{e: New(Config{ContextPreparation: true, InstructionScope: instructions.Scope{Root: projectAlias}})}
	source := w.ruleSource(core.Request{Workspace: alias})
	require.NotNil(t, source)
	data, err := json.Marshal(source)
	require.NoError(t, err)
	var restored ruleSource
	require.NoError(t, json.Unmarshal(data, &restored))
	// Retarget both original aliases after approval. Verification
	// must still use the directories selected by setup.
	outside := t.TempDir()
	write(outside, "policy.md", "unexpected replacement")
	for _, name := range []string{alias, projectAlias} {
		require.NoError(t, os.Remove(name))
		require.NoError(t, os.Symlink(outside, name))
	}

	for _, src := range []*ruleSource{source, &restored} {
		text, err := src.workspaceText()
		require.NoError(t, err)
		require.Contains(t, text, "trusted")
		require.Contains(t, text, filepath.Join(projectAlias, "work", "policy.md"))
		nested, err := src.nested([]string{filepath.Join(src.Workspace, "api", "x.go")})
		require.NoError(t, err)
		require.Len(t, nested, 1)
		require.Contains(t, nested[0].Text, "trusted")
	}
	require.NoError(t, os.Symlink(links, filepath.Join(workspace, "escape")))
	write(links, "private.md", "do not read")
	for _, file := range []string{alias + "/escape/private.md", alias + "/../private.md", projectAlias + "/AGENTS.md", links + "/private.md"} {
		write(workspace, "api/AGENTS.md", "@"+file)
		_, err = restored.nested([]string{filepath.Join(restored.Workspace, "api", "x.go")})
		require.ErrorContains(t, err, "include", file)
	}
}
