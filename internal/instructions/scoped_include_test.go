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

func TestScopedIncludeRelativeHardLinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	own := scopedFile(t, root, "api/AGENTS.md", "@a/guide.md\n@b/guide.md\n@b/again.md\n@a/shared.md\n@b/shared.md")
	guide := scopedFile(t, root, "api/a/guide.md", "guide\n@local.md")
	scopedFile(t, root, "api/a/local.md", "first local rule")
	scopedFile(t, root, "api/b/local.md", "second local rule")
	shared := scopedFile(t, root, "api/a/shared.md", "one common rule\n```\n@ignore.md\n```")
	for _, link := range []struct{ source, path string }{{guide, "guide.md"}, {guide, "again.md"}, {shared, "shared.md"}} {
		require.NoError(t, os.Link(link.source, filepath.Join(root, "api/b", link.path)))
	}
	check := func(text string) {
		t.Helper()
		for _, rule := range []string{"first local rule", "second local rule", "one common rule"} {
			assert.Equal(t, 1, strings.Count(text, rule), rule)
		}
		assert.Equal(t, 2, strings.Count(text, "is included above"))
	}
	startup, _, _, err := instructions.Assemble([]instructions.File{{Path: own}}, 0)
	require.NoError(t, err)
	check(startup)
	scope := instructions.Scope{Root: root}
	paths := []string{filepath.Join(root, "api/new.go")}
	before, err := scope.ForPatch(paths)
	require.NoError(t, err)
	require.Len(t, before, 1)
	check(before[0].Text)
	project, err := scope.ForWorkspace(filepath.Join(root, "api"))
	require.NoError(t, err)
	require.NotEmpty(t, project)
	check(project[len(project)-1].Text)
	scopedFile(t, root, "api/b/local.md", "other local rule")
	after, err := scope.ForPatch(paths)
	require.NoError(t, err)
	require.Len(t, after, 1)
	require.NotEqual(t, before[0].Version, after[0].Version)
	assert.Contains(t, after[0].Text, "other local rule")
	assert.NotContains(t, after[0].Text, "second local rule")
}

func TestScopedStartupRelativeHardLinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	user := scopedFile(t, root, "user.md", "@a/guide.md")
	guide := scopedFile(t, root, "a/guide.md", "@local.md")
	scopedFile(t, root, "a/local.md", "startup-only rule")
	scopedFile(t, root, "b/local.md", "project-only rule")
	require.NoError(t, os.Link(guide, filepath.Join(root, "b/guide.md")))
	scopedFile(t, root, "AGENTS.md", "@a/guide.md\n@b/guide.md")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	prompt, _, _, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(prompt, "startup-only rule"))
	assert.Equal(t, 1, strings.Count(prompt, "project-only rule"))
	require.NoError(t, os.Remove(filepath.Join(root, "a/local.md")))
	current, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, current, 1)
	assert.NotContains(t, current[0].Text, "startup-only rule")
	assert.Contains(t, current[0].Text, "project-only rule")
}

func TestStartupRelativeIncludeAliases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	guide := scopedFile(t, root, "a/guide.md", "@local.md")
	scopedFile(t, root, "a/local.md", "rule in the first directory")
	scopedFile(t, root, "b/local.md", "rule in the other directory")
	require.NoError(t, os.Symlink(guide, filepath.Join(root, "b/guide.md")))
	own := scopedFile(t, root, "AGENTS.md", "@a/guide.md\n@b/guide.md\n@b/guide.md")
	text, _, _, err := instructions.Assemble([]instructions.File{{Path: own}}, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(text, "rule in the first directory"))
	assert.Equal(t, 1, strings.Count(text, "rule in the other directory"))
	// Startup can follow an include link. Scoped updates may not.
	_, err = (instructions.Scope{Root: root}).ForWorkspace(root)
	require.Error(t, err)

	// A user include through the link cannot freeze the project's
	// direct read of the same guide in a different directory.
	user := scopedFile(t, root, "user.md", "@b/guide.md")
	scopedFile(t, root, "AGENTS.md", "@a/guide.md")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	prompt, _, _, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	assert.Contains(t, prompt, "rule in the first directory")
	assert.Contains(t, prompt, "rule in the other directory")
	scopedFile(t, root, "a/local.md", "revised project rule")
	current, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, current, 1)
	assert.Contains(t, current[0].Text, "revised project rule")
	assert.NotContains(t, current[0].Text, "rule in the other directory")
}

func TestScopedStartupSameParentLink(t *testing.T) {
	t.Parallel()
	root := physicalScopeRoot(t)
	user := scopedFile(t, root, "user.md", "@a/link.md")
	guide := scopedFile(t, root, "a/guide.md", "@local.md")
	scopedFile(t, root, "a/local.md", "startup-only rule")
	require.NoError(t, os.Symlink(guide, filepath.Join(root, "a/link.md")))
	scopedFile(t, root, "AGENTS.md", "@a/guide.md")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	prompt, _, _, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(prompt, "startup-only rule"))
	// Refresh must not read the user's same-directory expansion again.
	require.NoError(t, os.Remove(guide))
	current, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, current, 1)
	assert.Contains(t, current[0].Text, "is included above")
}
