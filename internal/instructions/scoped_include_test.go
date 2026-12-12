package instructions_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
)

func TestScopedIncludeVerification(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	scope := instructions.Scope{Root: root}
	local := scopedFile(t, root, "api/policy.md", "trusted")
	other := scopedFile(t, outside, "policy.md", "EXTERNAL")
	scopedFile(t, root, "api/docs/invalid.md", "\xff")
	scopedFile(t, root, "api/docs/outer.md", "@../policy.md")
	scopedFile(t, root, "valid/AGENTS.md", "unrelated")
	require.NoError(t, os.Symlink(other, filepath.Join(root, "api/docs/file-link")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "api/docs/alias")))
	require.NoError(t, os.Symlink(local, filepath.Join(root, "api/docs/inside-link")))
	paths := []string{filepath.Join(root, "api/new.go"), filepath.Join(root, "valid/file.go")}
	scopedFile(t, root, "api/AGENTS.md", "@./docs/outer.md")
	read := func(ref string) ([]instructions.Rule, error) {
		scopedFile(t, root, "api/docs/outer.md", "@"+ref)
		return scope.Refresh(paths, nil)
	}
	scopedFile(t, root, "api/.gitignore", "trusted")
	scopedFile(t, root, "api/.agents-extra/policy.md", "trusted")
	for _, ref := range []string{"../policy.md", local, "../.gitignore", "../.agents-extra/policy.md"} {
		rules, err := read(ref)
		require.NoError(t, err)
		require.Len(t, rules, 2)
		assert.Contains(t, rules[0].Text, "trusted")
	}
	for _, component := range []string{".GiT", ".AgEnts", ".ssh", ".aws", ".UAH", ".UaGent", ".CODEX", ".claude"} {
		// Use existing files so an ordinary missing-file error cannot pass.
		scopedFile(t, root, "api/"+component+"/private", "PROTECTED")
		rules, err := read("../" + component + "/private")
		require.ErrorContains(t, err, "protected instruction path", component)
		require.Len(t, rules, 1)
		assert.Equal(t, "unrelated", rules[0].Text)
	}
	for _, ref := range []string{
		"missing.md", "invalid.md", "file-link", "inside-link", "alias/policy.md",
		"missing/../../policy.md", "alias/../../policy.md", "../policy.md/", "../policy.md/.",
		"../policy.md/..", "../policy.md//", "../policy.md/../policy.md", "../.git/../policy.md",
		"~/outside.md", other,
	} {
		t.Run(ref, func(t *testing.T) {
			rules, err := read(ref)
			require.ErrorContains(t, err, "include", ref)
			require.Len(t, rules, 1, ref)
			assert.Equal(t, "unrelated", rules[0].Text, ref)
			strict, err := scope.ForPatch(paths)
			require.ErrorContains(t, err, "include", ref)
			assert.Nil(t, strict)
		})
	}
}

func TestScopedIncludeProseAndStartup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	text := "Ask @maintainer about this.\n@team please review\nhello@example.org\n@ alone\n~~~text\n@missing.md\n~~~"
	file := scopedFile(t, root, "AGENTS.md", text)
	scope := instructions.Scope{Root: root}
	rules, err := scope.ForPaths([]string{root}, true)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, text, rules[0].Text)
	scopedFile(t, root, "AGENTS.md", "@missing.md\n@local-link")
	scopedFile(t, root, "source", "permitted at startup")
	require.NoError(t, os.Symlink("source", filepath.Join(root, "local-link")))
	startup, _, _, err := instructions.AssembleForScope([]instructions.File{{Path: file}}, 0, &scope)
	require.NoError(t, err)
	assert.Contains(t, startup, "uah could not include")
	assert.Contains(t, startup, "permitted at startup")
	_, err = scope.ForPaths([]string{root}, true)
	assert.ErrorContains(t, err, "include")
}
