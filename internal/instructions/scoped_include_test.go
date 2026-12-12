package instructions_test

import (
	"os"
	"path/filepath"
	"strings"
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
	rules, err := scope.ForWorkspace(root)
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
	_, err = scope.ForWorkspace(root)
	assert.ErrorContains(t, err, "include")
}

func TestScopedIncludeAliases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "own guidance\n@agents.md\n@Docs/Policy.md\n@docs/policy.md")
	scopedFile(t, root, "api/Docs/Policy.md", "shared guidance")
	if _, err := os.Stat(filepath.Join(root, "api", "agents.md")); err != nil {
		t.Skip("case-sensitive checkout")
	}
	scope := instructions.Scope{Root: root}
	rules, err := scope.ForPatch([]string{filepath.Join(root, "api/new.go")})
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, 1, strings.Count(rules[0].Text, "own guidance"))
	assert.Equal(t, 1, strings.Count(rules[0].Text, "shared guidance"))
	assert.Contains(t, rules[0].Text, "is an instruction file of its own")
	assert.Contains(t, rules[0].Text, "is included above")
}

func TestScopedIncludeHardLinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	own := scopedFile(t, root, "api/AGENTS.md", "own guidance\n@own.md\n@policy.md\n@alias.md\n@tail.md")
	shared := scopedFile(t, root, "api/policy.md", strings.Repeat("x", instructions.MaxIncludeBytes-24))
	scopedFile(t, root, "api/tail.md", "last rule")
	for from, to := range map[string]string{own: "own.md", shared: "alias.md"} {
		require.NoError(t, os.Link(from, filepath.Join(root, "api", to)))
	}
	startup, _, _, err := instructions.Assemble([]instructions.File{{Path: own}}, 0)
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	rules, err := scope.ForPatch([]string{filepath.Join(root, "api/new.go")})
	require.NoError(t, err)
	require.Len(t, rules, 1)
	for _, text := range []string{startup, rules[0].Text} {
		assert.Equal(t, 1, strings.Count(text, "own guidance"))
		assert.Equal(t, 1, strings.Count(text, "last rule"))
		assert.Equal(t, 1, strings.Count(text, "is an instruction file of its own"))
		assert.Equal(t, 1, strings.Count(text, "is included above"))
	}
}

func TestScopedIncludeAfterDisplayLimit(t *testing.T) {
	t.Parallel()
	for _, n := range []int{instructions.MaxIncludeBytes, instructions.MaxIncludeBytes + 1} {
		root := t.TempDir()
		scope := instructions.Scope{Root: root}
		scopedFile(t, root, "api/AGENTS.md", "@large.md\n@policy.md")
		scopedFile(t, root, "api/large.md", strings.Repeat("x", n))
		paths := []string{filepath.Join(root, "api/file.go")}
		_, err := scope.ForPatch(paths)
		assert.Error(t, err)
		scopedFile(t, root, "api/policy.md", "first hidden policy")
		before, err := scope.ForPatch(paths)
		require.NoError(t, err)
		require.Len(t, before, 1)
		require.NotContains(t, before[0].Text, "first hidden policy")
		scopedFile(t, root, "api/policy.md", "other hidden policy")
		after, err := scope.ForPatch(paths)
		require.NoError(t, err)
		require.Len(t, after, 1)
		require.Equal(t, before[0].Text, after[0].Text)
		assert.NotEqual(t, before[0].Version, after[0].Version)
		scopedFile(t, root, "api/policy.md", "\xff")
		_, err = scope.ForPatch(paths)
		assert.Error(t, err)
	}
}
