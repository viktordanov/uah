package embedded

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/core"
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

func TestPreparedDirectoryReplaced(t *testing.T) {
	t.Parallel()
	for _, replace := range []string{"project", "workspace", "rename"} {
		t.Run(replace, func(t *testing.T) {
			parent := t.TempDir()
			root := filepath.Join(parent, "repo")
			workspace := filepath.Join(root, "work")
			setup := func(dir, body string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "api"), 0700))
				for _, f := range []string{"AGENTS.md", "api/AGENTS.md"} {
					require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte(body), 0600))
				}
			}
			setup(workspace, "trusted")
			w := wiring{e: New(Config{ContextPreparation: true, InstructionScope: instructions.Scope{Root: root}})}
			req := core.Request{Workspace: workspace}
			source := w.ruleSource(req)
			target := filepath.Join(source.Workspace, "api", "item.go")
			before, err := source.nested([]string{target})
			require.NoError(t, err)
			require.Len(t, before, 1)
			require.Contains(t, before[0].Text, "trusted")
			text, err := source.workspaceText()
			require.NoError(t, err)
			require.Contains(t, text, "trusted")
			data, err := json.Marshal(source)
			require.NoError(t, err)
			var restored ruleSource
			require.NoError(t, json.Unmarshal(data, &restored))
			swap := workspace
			if replace == "project" {
				swap = root
			}
			require.NoError(t, os.Rename(swap, filepath.Join(parent, "original")))
			if replace != "rename" {
				other := t.TempDir()
				require.NoError(t, os.Symlink(other, swap))
			}
			setup(workspace, "unrelated")
			for _, src := range []*ruleSource{source, &restored} {
				text, err = src.workspaceText()
				require.Error(t, err)
				require.Empty(t, text)
				rules, err := src.nested([]string{target})
				require.Error(t, err)
				require.Empty(t, rules)
				state := &preparedState{source: src, known: map[string]string{}}
				updates := state.pathRules(nil, []core.UserInput{{ID: "task", Text: "api/item.go"}})
				require.NotContains(t, fmt.Sprint(updates), "unrelated")
				require.NotEmpty(t, updates)
			}
		})
	}
}

func TestPreparedDivergentChain(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"sibling", "outside", "ancestor"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, "shared")
			if name == "outside" {
				target = t.TempDir()
			}
			if name == "ancestor" {
				target = root
			}
			team := filepath.Join(root, "team")
			require.NoError(t, os.MkdirAll(target, 0700))
			require.NoError(t, os.Mkdir(team, 0700))
			require.NoError(t, os.WriteFile(filepath.Join(team, "AGENTS.md"), []byte("original team policy"), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(target, "AGENTS.md"), []byte("other policy"), 0600))
			alias := filepath.Join(team, "link")
			require.NoError(t, os.Symlink(target, alias))
			w := wiring{e: New(Config{ContextPreparation: true, InstructionScope: instructions.Scope{Root: root}.Bind(alias)})}
			source := w.ruleSource(core.Request{Workspace: alias})
			require.NotNil(t, source)
			data, err := json.Marshal(source)
			require.NoError(t, err)
			var restored ruleSource
			require.NoError(t, json.Unmarshal(data, &restored))
			for _, src := range []*ruleSource{source, &restored} {
				text, err := src.workspaceText()
				require.Error(t, err, "cannot replace the team policy with %q", text)
				require.Empty(t, text)
			}
		})
	}
}

func TestPreparedSameAncestorSpelling(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	api := filepath.Join(root, "src", "api")
	require.NoError(t, os.MkdirAll(api, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "src", "AGENTS.md"), []byte("trusted ancestor"), 0600))
	alias := filepath.Join(root, "SRC", "api")
	if _, err := os.Stat(alias); err != nil {
		// Give case-sensitive volumes the same parent identity.
		require.NoError(t, os.Symlink("src", filepath.Join(root, "SRC")))
	}
	w := wiring{e: New(Config{ContextPreparation: true, InstructionScope: instructions.Scope{Root: root}.Bind(alias)})}
	source := w.ruleSource(core.Request{Workspace: alias})
	require.NotNil(t, source)
	text, err := source.workspaceText()
	require.NoError(t, err)
	require.Contains(t, text, "trusted ancestor")
	require.False(t, changedChain(root, alias, "src/api"))
	require.True(t, changedChain(root, alias, "other/api"))
}
