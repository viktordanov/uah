package instructions_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
	"github.com/viktordanov/uah/internal/sandbox"
)

func TestTaskPaths(t *testing.T) {
	t.Parallel()
	text := "Read @api/main.go:12:3, `pkg/with spaces/new.go`, [link](docs/intro.md#L2-L7) and ./src/a.c. " +
		"Ignore https://example.com/api/main.go ../outside/api.go .git/objects/x .uah/sessions/t " +
		".codex/notes .agents/skills/x $TMPDIR/a ~/other/a ./src/*"
	assert.Equal(t, []string{"api/main.go", "pkg/with spaces/new.go", "docs/intro.md", "./src/a.c"}, instructions.TaskPaths(text))
}

func TestTaskPathsFinalTraversal(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"api/..", "`api/..`", "@api/..", "read 'api/..' now", "inspect \"api/..\".",
		"api/..!", "api/..:3.", "api/../", "api/.git/..", "api/.., api/...?", "[api/..](api/..)",
	} {
		assert.Empty(t, instructions.TaskPaths(text), text)
	}
	assert.Equal(t, []string{"api/main.go", "docs/"}, instructions.TaskPaths("see api/main.go. Also docs/."))
}

func TestTaskPathsRepeatedMentions(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("api/main.go:123 ", 50) + "also check docs/guide.md"
	assert.Equal(t, []string{"api/main.go", "docs/guide.md"}, instructions.TaskPaths(text))
	assert.Empty(t, instructions.TaskPaths(strings.Repeat("word ", 1<<16)))
}

func scopedFile(t *testing.T, root, rel, text string) string {
	t.Helper()
	full := filepath.Join(root, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
	require.NoError(t, os.WriteFile(full, []byte(text), 0o600))

	return full
}

func TestScopedRulesSpecificity(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "AGENTS.md", "top")
	scopedFile(t, root, "api/AGENTS.md", "ignored")
	override := scopedFile(t, root, "api/AGENTS.override.md", "override\n@local.md")
	scopedFile(t, root, "api/local.md", "in scope")
	fallback := scopedFile(t, root, "api/db/CLAUDE.md", "fallback")
	scopedFile(t, root, "api/unused/AGENTS.md", "unrelated")
	scope := instructions.Scope{Root: root, FallbackFilenames: []string{"../AGENTS.md", "CLAUDE.md"}}
	rules, err := scope.ForPaths([]string{"api/db/new/not-created.go", filepath.Join(root, "api/db"), "api/other.go"})
	require.NoError(t, err)
	require.Len(t, rules, 2)
	assert.Equal(t, override, rules[0].File)
	assert.Contains(t, rules[0].Text, "override")
	assert.Contains(t, rules[0].Text, "in scope")
	assert.Equal(t, fallback, rules[1].File)
	assert.Equal(t, "fallback", rules[1].Text)
	all, err := scope.ForWorkspace(filepath.Join(root, "api/db"))
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, "top", all[0].Text)
}

func TestScopedRulesConfined(t *testing.T) {
	t.Parallel()
	root, other := t.TempDir(), t.TempDir()
	outside := scopedFile(t, other, "AGENTS.md", "EXTERNAL")
	scopedFile(t, root, ".git/AGENTS.md", "PROTECTED")
	scopedFile(t, root, ".codex/token", "PROTECTED")
	scopedFile(t, root, "api/AGENTS.md", "incomplete rules\n@"+outside+"\n@../escape/AGENTS.md\n@../alias/token\n@../.codex/token")
	scopedFile(t, root, "local/AGENTS.md", "local rules")
	require.NoError(t, os.Symlink(other, filepath.Join(root, "escape")))
	require.NoError(t, os.Symlink(".codex", filepath.Join(root, "alias")))
	require.NoError(t, os.Mkdir(filepath.Join(root, "docs"), 0o700))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "docs/AGENTS.md")))
	scope := instructions.Scope{Root: root}
	paths := []string{outside, "../unsafe/file", "escape/file.go", ".git/a", "docs/new.md", "api/one.go", "local/main.go"}
	rules, err := scope.Refresh(paths, nil)
	require.ErrorContains(t, err, "cannot verify instruction link")
	require.ErrorContains(t, err, "cannot verify include")
	require.Len(t, rules, 1, "an uncertain rule must not look like a deletion")
	assert.Contains(t, rules[0].Text, "local rules")
	assert.NotContains(t, rules[0].Text, "EXTERNAL")
	assert.NotContains(t, rules[0].Text, "PROTECTED")
	_, err = scope.ForPaths(paths)
	require.ErrorContains(t, err, "cannot verify include")
}

func TestScopedRuleFileLinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := scopedFile(t, root, "shared/policy.md", "approved local policy")
	outside := scopedFile(t, t.TempDir(), "policy.md", "outside")
	scopedFile(t, root, ".hidden/policy", "hidden")
	scopedFile(t, root, ".git/policy", "protected")
	scopedFile(t, root, "api/fallback", "incorrect fallback")
	require.NoError(t, os.Symlink(".git", filepath.Join(root, "alias")))
	require.NoError(t, os.Symlink("shared/policy.md", filepath.Join(root, "chain")))
	link := filepath.Join(root, "api/AGENTS.md")
	scope := instructions.Scope{Root: root, FallbackFilenames: []string{"fallback"}}
	targets := []string{filepath.Join(root, "api/main.go")}
	for _, target := range []string{"../shared/policy.md", path} {
		require.NoError(t, os.Symlink(target, link))
		rules, err := scope.ForPatch(targets)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.Equal(t, "approved local policy", rules[0].Text)
		assert.Equal(t, link, rules[0].File)
		require.NoError(t, os.Remove(link))
	}
	for _, target := range []string{outside, "../../outside", "../.hidden/policy", "../.git/policy", "../alias/policy", "../chain", "../missing", "../alias/../shared/policy.md", "../shared/policy.md/"} {
		require.NoError(t, os.Symlink(target, link))
		rules, err := scope.Refresh(targets, nil)
		require.ErrorContains(t, err, "cannot verify instruction link", target)
		assert.Empty(t, rules, target)
		_, err = scope.ForPatch(targets)
		require.ErrorContains(t, err, "cannot verify instruction link", target)
		require.NoError(t, os.Remove(link))
	}
}

func TestScopedRetainedParentsAndBudgets(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root}
	var known []string
	for i := range 128 {
		dir := fmt.Sprintf("area%03d", i)
		scopedFile(t, root, dir+"/AGENTS.md", "new parent")
		known = append(known, filepath.Join(root, dir, "gone"))
	}
	rules, err := scope.Refresh(nil, known)
	require.NoError(t, err)
	require.Len(t, rules, 256)
	assert.Equal(t, "new parent", rules[254].Text)
	assert.Empty(t, rules[255].File, "a missing leaf still gets its deletion")
	require.NoError(t, os.Mkdir(filepath.Join(root, "extra"), 0o700))
	rules, err = scope.Refresh([]string{"extra/file.go"}, known)
	require.ErrorContains(t, err, "too many directories")
	assert.Len(t, rules, 256, "a partial check keeps its successful results")
}

func TestScopedMissingDeliveredLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root}
	paths := []string{"../outside/file", ".git/missing-x/file", "never/file"}
	for i := range 129 {
		paths = append(paths, fmt.Sprintf("missing-%03d/file", i))
	}
	rules, err := scope.RefreshDelivered(paths, nil, func(path string) bool {
		assert.True(t, strings.HasPrefix(path, root+string(filepath.Separator)))
		assert.NotContains(t, path, ".git")
		assert.NotContains(t, path, "outside")
		return strings.HasPrefix(filepath.Base(path), "missing-")
	})
	require.ErrorContains(t, err, "too many directories")
	require.Len(t, rules, 128)
	for _, rule := range rules {
		assert.Empty(t, rule.File)
		assert.Equal(t, root, filepath.Dir(rule.Directory))
	}
}

func TestScopedRulesRejectProtectedIncludeSuffix(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/policy", "WRONG FILE")
	scopedFile(t, root, "guide", "local guide")
	scope := instructions.Scope{Root: root}
	for _, ref := range []string{"policy/.git/config", "policy/.SSH/key", ".git/../policy"} {
		scopedFile(t, root, "api/AGENTS.md", "@"+ref+"\n@../guide")
		rules, err := scope.ForPaths([]string{"api/.git/config"})
		require.ErrorContains(t, err, "cannot verify include")
		assert.Empty(t, rules)
	}
	scopedFile(t, root, "api/AGENTS.md", "@../guide")
	rules, err := scope.ForPaths([]string{"api/.git/config"})
	require.NoError(t, err)
	require.Len(t, rules, 1, "protected children still inherit ancestor rules")
	assert.Contains(t, rules[0].Text, "local guide")
}

func TestScopedRulesShareOneBudget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "alpha")
	scopedFile(t, root, "api/db/AGENTS.md", strings.Repeat("β", 100))
	rules, err := (instructions.Scope{Root: root, MaxBytes: 10}).ForPaths([]string{"api/db/new.go"})
	require.NoError(t, err)
	require.Len(t, rules, 2)
	assert.LessOrEqual(t, len(rules[0].Text)+len(rules[1].Text), 10)
	assert.True(t, rules[1].Truncated)
	assert.True(t, utf8.ValidString(rules[1].Text))
}

func TestTaskPathsInProse(t *testing.T) {
	t.Parallel()
	got := instructions.TaskPaths("Don't edit api/main.go until you've read 'docs/first steps.md'.")
	assert.Equal(t, []string{"api/main.go", "docs/first steps.md"}, got)
}

func TestScopeVersionsIncludeHiddenTail(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 6}
	scopedFile(t, root, "api/AGENTS.md", "parent")
	path := scopedFile(t, root, "api/db/AGENTS.md", "hidden A")
	read := func() instructions.Rule {
		rules, err := scope.ForPaths([]string{"api/db/a.go"})
		require.NoError(t, err)
		return rules[len(rules)-1]
	}
	a := read()
	require.NoError(t, os.WriteFile(path, []byte("hidden B"), 0o600))
	b := read()
	require.Empty(t, a.Text)
	assert.Equal(t, a.Text, b.Text)
	assert.NotEmpty(t, b.Version)
	assert.NotEqual(t, a.Version, b.Version)
	assert.Equal(t, b, read())

	scope.MaxBytes = 512
	scopedFile(t, root, "api/db/AGENTS.md", "@guide.md")
	large := strings.Repeat("x", instructions.MaxIncludeBytes)
	included := scopedFile(t, root, "api/db/guide.md", large+"a")
	a = read()
	require.NoError(t, os.WriteFile(included, []byte(large+"b"), 0o600))
	b = read()
	assert.Equal(t, a.Text, b.Text)
	assert.NotEqual(t, a.Version, b.Version)

	require.NoError(t, os.Truncate(included, (8<<20)+1))
	_, err := scope.ForPaths([]string{"api/db/a.go"})
	require.ErrorContains(t, err, "verification limit")
}

func TestScopeDoesNotExpandPartialDirective(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "@guide.md")
	scopedFile(t, root, "api/guide", "wrong")
	scopedFile(t, root, "api/guide.md", "right")
	scope := instructions.Scope{Root: root, MaxBytes: 6}
	first, err := scope.ForPaths([]string{"api/main.go"})
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.True(t, first[0].Truncated)
	assert.NotContains(t, first[0].Text, "@guide")
	assert.NotContains(t, first[0].Text, "<inclu")
	scopedFile(t, root, "api/guide", "different")
	second, err := scope.ForPaths([]string{"api/main.go"})
	require.NoError(t, err)
	assert.Equal(t, first, second, "the similarly named file must never have been read")
}

func TestScopeVersionIndependentOfDisplayBudget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "a/AGENTS.md", strings.Repeat("x", 256))
	scopedFile(t, root, "b/AGENTS.md", "@guide.md")
	scopedFile(t, root, "b/guide.md", "the real guide")
	scope := instructions.Scope{Root: root, MaxBytes: 256}
	all, err := scope.ForPaths([]string{"a/f", "b/g"})
	require.NoError(t, err)
	only, err := scope.ForPaths([]string{"b/g"})
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.Len(t, only, 1)
	assert.Empty(t, all[1].Text)
	assert.Contains(t, only[0].Text, "the real guide")
	assert.NotEmpty(t, only[0].Version)
	assert.Equal(t, all[1].Version, only[0].Version)
}

func TestScopeDoesNotExpandPartialNestedDirective(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "@outer")
	scopedFile(t, root, "api/outer", strings.Repeat(" ", instructions.MaxIncludeBytes+1-len("@guide"))+"@guide.md")
	scopedFile(t, root, "api/guide", "wrong file")
	scopedFile(t, root, "api/guide.md", "right file, beyond the limit")
	scope := instructions.Scope{Root: root}
	rules, err := scope.ForPaths([]string{"api/main.go"})
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.True(t, rules[0].Truncated)
	assert.NotContains(t, rules[0].Text, "wrong file")
	assert.NotContains(t, rules[0].Text, "right file, beyond the limit")
}

func TestScopedIncludeNamesLongTarget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "@policy.md")
	policy := scopedFile(t, root, "api/policy.md", strings.Repeat("x", instructions.MaxIncludeBytes+17))
	scope := instructions.Scope{Root: root}
	rules, err := scope.ForPaths([]string{"api/main.go"})
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.True(t, rules[0].Truncated)
	assert.True(t, strings.Contains(rules[0].Text, "read "+policy+" for the rest"))
}

func TestScopedProtectedPathKeepsAncestors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "eligible")
	scopedFile(t, root, "api/.claude/AGENTS.md", "protected")
	scope := instructions.Scope{Root: root}
	for _, paths := range [][]string{{"api/.claude/settings.json"}, instructions.TaskPaths("read api/.claude/settings.json")} {
		rules, err := scope.ForPaths(paths)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.Equal(t, "eligible", rules[0].Text)
	}
	assert.Empty(t, instructions.TaskPaths("inspect api/../other/file and api/.claude/../a"))
}

func TestScopePartialTaskAndStrictPatch(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "API")
	scopedFile(t, root, "docs/AGENTS.md", "\xff")
	scopedFile(t, root, "ui/AGENTS.md", "UI")
	scope := instructions.Scope{Root: root}
	paths := []string{"api/file", "docs/file", "ui/file"}
	rules, err := scope.Refresh(paths, []string{filepath.Join(root, "docs")})
	require.ErrorContains(t, err, "docs/AGENTS.md")
	require.Len(t, rules, 2)
	assert.Equal(t, "API", rules[0].Text)
	assert.Equal(t, "UI", rules[1].Text)
	rules, err = scope.ForPaths(paths)
	require.ErrorContains(t, err, "docs/AGENTS.md")
	assert.Nil(t, rules)

	require.NoError(t, os.Truncate(filepath.Join(root, "docs/AGENTS.md"), (8<<20)+1))
	rules, err = scope.Refresh(paths, nil)
	require.ErrorContains(t, err, "verification limit")
	require.Len(t, rules, 2)
	assert.Equal(t, "UI", rules[1].Text, "refusing an oversized file spends no bytes on it")
}

func TestTaskPathsDynamicRoutes(t *testing.T) {
	t.Parallel()
	got := instructions.TaskPaths("edit app/users/[id]/page.tsx, [lang]/home, app/[...slug], [locale]/(admin)/[id], [app/[id]/index], and [docs/guide.md](docs/guide.md#L1)")
	assert.Equal(t, []string{"app/users/[id]/page.tsx", "[lang]/home", "app/[...slug]", "[locale]/(admin)/[id]", "app/[id]/index", "docs/guide.md"}, got)
}

func TestScopedProtectedNames(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root}
	scopedFile(t, root, "api/AGENTS.md", "parent")
	for _, name := range sandbox.ProtectedNames {
		scopedFile(t, root, "api/"+name+"/AGENTS.md", "private")
		assert.Empty(t, instructions.TaskPaths(name+"/task "+strings.ToUpper(name)+"/task"))
		assert.Equal(t, []string{"api", name + "-example/file"}, instructions.TaskPaths("api/"+name+"/task "+name+"-example/file"))
		paths := []string{filepath.Join(root, "api", name, "task")}
		rules, err := scope.Refresh(paths, nil)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.Equal(t, "parent", rules[0].Text)
		rules, err = scope.ForPatch(paths)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.Equal(t, "parent", rules[0].Text)
	}
}

func TestTaskPathsEmphasis(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"**api/main.go**", "*api/main.go*", "***api/main.go***.", "[**api/main.go**]", "**[api/main.go]**", "__api/main.go__", "_api/main.go_", "**@api/main.go:12**"} {
		assert.Equal(t, []string{"api/main.go"}, instructions.TaskPaths("Please edit "+path), path)
	}
	for _, path := range []string{"?pi/main.go", ",?pi/main.go", "@?pi/main.go", "api/*.go", "**/api/main.go", "**/api/**", "*/api/*", "*api/*.go*", "**api/../other.go**", "**api/..**", "**api/.git/..**", "**.agents/private**", "api/**", "api/file*"} {
		assert.Empty(t, instructions.TaskPaths("Ignore "+path), path)
	}
	assert.Equal(t, []string{"_api/__init__.py", "__api/foo__", "src/_test.go"}, instructions.TaskPaths("_api/__init__.py "+"`__api/foo__`"+" src/_test.go"))
}

func TestScopedRuleLinkSetupAlias(t *testing.T) {
	t.Parallel()
	root, other := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(root, alias))
	scopedFile(t, root, "api/policy.md", "trusted")
	scopedFile(t, other, "api/policy.md", "wrong")
	file := filepath.Join(root, "api/AGENTS.md")
	require.NoError(t, os.Symlink(filepath.Join(alias, "api/policy.md"), file))
	scope := instructions.Scope{Root: root, Aliases: []instructions.RootAlias{{Path: alias, Root: root}}}
	scope = scope.Bind(filepath.Join(root, "api"))
	path := []string{filepath.Join(root, "api/main.go")}
	initial, err := scope.ForWorkspace(filepath.Join(root, "api"))
	require.NoError(t, err)
	require.Len(t, initial, 2)
	assert.Equal(t, "trusted", initial[1].Text)

	require.NoError(t, os.Remove(alias))
	require.NoError(t, os.Symlink(other, alias))
	rules, err := scope.ForPatch(path)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, "trusted", rules[0].Text)
	assert.Equal(t, initial[1].Version, rules[0].Version)

	// A lookalike outside the setup prefix must still fail closed.
	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Symlink(filepath.Join(alias+"2", "api/policy.md"), file))
	_, err = scope.ForPatch(path)
	require.Error(t, err)
}

func TestScopedRuleOwnLinkTarget(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/policy.md", "@policy.md\napply this exactly once\n@next.md")
	scopedFile(t, root, "api/next.md", "next rule")
	require.NoError(t, os.Symlink("policy.md", filepath.Join(root, "api", "AGENTS.md")))
	scope := instructions.Scope{Root: root}
	path := filepath.Join(root, "api", "main.go")
	rules, err := scope.Refresh([]string{path}, nil)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.Equal(t, 1, strings.Count(rules[0].Text, "apply this exactly once"))
	assert.Contains(t, rules[0].Text, "instruction file of its own")
	assert.Equal(t, 1, strings.Count(rules[0].Text, "next rule"))
	check, err := scope.ForPatch([]string{path})
	require.NoError(t, err)
	require.Equal(t, rules, check)
}

func TestScopedStoredSpelling(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := scopedFile(t, root, "api/Deep/AGENTS.md", "apply once")
	scope := instructions.Scope{Root: root}
	dirs := []string{"API/deep/main.go", "api/deep/a.go", "api/Deep/other.go"}
	alias := filepath.Join(root, "API", "deep", "AGENTS.md")
	if _, err := os.Stat(alias); os.IsNotExist(err) {
		scopedFile(t, root, "API/deep/AGENTS.md", "distinct")
		rules, err := scope.Refresh(dirs, nil)
		require.NoError(t, err)
		require.Len(t, rules, 4)
		require.Equal(t, "distinct", rules[1].Text)
		require.Equal(t, file, rules[3].File)
		return
	}
	rules, err := scope.Refresh(dirs, []string{filepath.Dir(file)})
	require.NoError(t, err)
	require.Len(t, rules, 2)
	require.Equal(t, file, rules[1].File)
	require.Equal(t, filepath.Dir(file), rules[1].Directory)
	check, err := scope.ForPatch([]string{filepath.Join(root, "api/Deep/new.go")})
	require.NoError(t, err)
	require.Equal(t, check, rules)
	mentions := []string{"API/deep/new/file.go", filepath.Join(root, "API", "DEEP", "new.go"), "API/../unchanged"}
	current, err := scope.RefreshTasks(mentions, nil)
	require.NoError(t, err)
	require.Equal(t, check, current)
	require.Equal(t, []string{"api/Deep/new/file.go", filepath.Join(root, "api", "Deep", "new.go"), "API/../unchanged"}, mentions)
	// A prior spelling is withdrawn only when the replacement can be read.
	prior := filepath.Dir(file)
	require.NoError(t, os.Rename(prior, filepath.Join(root, "api", "moved")))
	renamed := filepath.Join(root, "api", "DEEP")
	require.NoError(t, os.Rename(filepath.Join(root, "api", "moved"), renamed))
	seen := func(dir string) bool { return dir == prior }
	checked := make(map[string]bool)
	_, err = scope.RefreshKnownTasks([]string{"api/DEEP/new.go"}, nil, seen, checked)
	require.NoError(t, err)
	aliases, err := scope.RefreshKnownTasks(nil, []string{prior}, seen, checked)
	require.NoError(t, err)
	require.Equal(t, []instructions.Rule{{Directory: prior}}, aliases)
	current, err = scope.RefreshDelivered(nil, []string{prior}, seen)
	require.NoError(t, err)
	require.Len(t, current, 3)
	require.Equal(t, renamed, current[1].Directory)
	require.Equal(t, "apply once", current[1].Text)
	require.Equal(t, instructions.Rule{Directory: prior}, current[2])
	scopedFile(t, root, "api/DEEP/AGENTS.md", "\xff")
	clear(checked)
	_, err = scope.RefreshKnownTasks([]string{"api/DEEP/new.go"}, nil, seen, checked)
	require.Error(t, err)
	aliases, err = scope.RefreshKnownTasks(nil, []string{prior}, seen, checked)
	require.NoError(t, err, "the current error is already reported")
	require.Empty(t, aliases, "no alias withdrawal on a failed check")
	current, err = scope.RefreshDelivered(nil, []string{prior}, seen)
	require.Error(t, err)
	require.Len(t, current, 1)
	require.Equal(t, filepath.Join(root, "api"), current[0].Directory)
}

func TestScopedUTF8Limit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	path := filepath.Join(root, "api", "new.go")
	for _, prefix := range []string{"a", "ab", "abc", "abcd", strings.Repeat("x", 32767)} {
		for _, suffix := range []string{"\xffx", "\xf0\x80\x80\x80", "\xe2\x82", "\xed\xa0\x80", "a\xff"} {
			scopedFile(t, root, "api/AGENTS.md", prefix+suffix)
			rules, err := scope.ForPatch([]string{path})
			assert.Empty(t, rules)
			assert.ErrorContains(t, err, "UTF-8")
		}
		scopedFile(t, root, "api/AGENTS.md", prefix+"🐈 remaining rules")
		rules, err := scope.ForPatch([]string{path})
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.Equal(t, prefix[:min(4, len(prefix))], rules[0].Text)
		assert.True(t, rules[0].Truncated)
	}
}

func BenchmarkScopedSiblings(b *testing.B) {
	root := b.TempDir()
	// Irrelevant directory entries must not multiply by the path count.
	for i := range 512 {
		f, err := os.Create(filepath.Join(root, fmt.Sprintf("file%d", i)))
		if err != nil {
			b.Fatal(err)
		}
		if err := f.Close(); err != nil {
			b.Fatal(err)
		}
	}
	var paths []string
	for i := range 64 {
		base := fmt.Sprintf("api%d", i)
		if err := os.Mkdir(filepath.Join(root, base), 0o700); err != nil {
			b.Fatal(err)
		}
		paths = append(paths, base+"/new.go")
	}
	scope := instructions.Scope{Root: root}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rules, err := scope.Refresh(paths, nil)
		if err != nil || len(rules) != len(paths) {
			b.Fatalf("got %d siblings, err %v", len(rules), err)
		}
	}
}

func TestScopedUTF8LimitCountsRejectedBytes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	value := strings.Repeat("x", 4<<20)
	scopedFile(t, root, "a/AGENTS.md", value+"\xff")
	scopedFile(t, root, "b/AGENTS.md", value)
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	rules, err := scope.Refresh([]string{"a/new.go", "b/new.go"}, nil)
	require.Empty(t, rules)
	require.ErrorContains(t, err, "UTF-8")
	require.ErrorContains(t, err, "verification limit")
}

// Only remove the actual pair of delimiters. A quoted filename
// can have a sibling that differs by one punctuation mark.
func TestTaskPathsQuotedDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "my package/AGENTS.md", "top rule")
	for _, text := range []string{"inspect 'my package'", "inspect \"my package\"", "inspect `my package`"} {
		paths := instructions.TaskPaths(text)
		require.Equal(t, []string{"my package"}, paths)
		rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.Equal(t, "top rule", rules[0].Text)
	}
	assert.Empty(t, instructions.TaskPaths("inspect my package and '.git' or '..'"))
}

func TestTaskPathsQuotedPunctuation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root}
	scopedFile(t, root, "api/generated/AGENTS.md", "wrong rule")
	for _, name := range []string{"?pi/main.go", "api/generated!", "api/generated.", "api/generated:", "api/generated?", "api/generated;", "api/generated}", "api/generated'", "api/generated:12", "api/[linked]", "[outer/path]", "!odd/file", "api/with space!"} {
		for _, quote := range []string{"\x60", "\"", "'"} {
			if strings.Contains(name, quote) {
				continue
			}
			paths := instructions.TaskPaths("edit " + quote + name + quote + ".")
			assert.Equal(t, []string{name}, paths, name)
		}
	}
	scopedFile(t, root, "api/generated!/AGENTS.md", "right rule")
	rules, err := scope.Refresh(instructions.TaskPaths("edit \x60api/generated!\x60"), nil)
	require.NoError(t, err)
	require.Len(t, rules, 2)
	assert.Equal(t, "right rule", rules[1].Text)
}

func BenchmarkScopedUnicode(b *testing.B) {
	root := b.TempDir()
	for i := range 1536 {
		f, err := os.Create(filepath.Join(root, fmt.Sprintf("file%d", i)))
		if err != nil {
			b.Fatal(err)
		}
		if err := f.Close(); err != nil {
			b.Fatal(err)
		}
	}
	var paths []string
	for i := range 12 {
		base := fmt.Sprintf("проба%d", i)
		if err := os.Mkdir(filepath.Join(root, base), 0o700); err != nil {
			b.Fatal(err)
		}
		paths = append(paths, base+"/new.go")
	}
	scope := instructions.Scope{Root: root}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rules, err := scope.Refresh(paths, nil)
		if err != nil || len(rules) != len(paths) {
			b.Fatalf("got %d siblings, err %v", len(rules), err)
		}
	}
}

func TestTaskPathsQuotedRoutes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root}
	scopedFile(t, root, "routes/AGENTS.md", "parent policy")
	scopedFile(t, root, "routes/$userId/AGENTS.md", "route policy")
	path := "routes/$userId/settings.tsx"
	for _, quote := range []string{"\"", "'", "\x60"} {
		paths := instructions.TaskPaths("inspect " + quote + path + quote)
		require.Equal(t, []string{path}, paths)
		rules, err := scope.ForPaths(paths)
		require.NoError(t, err)
		require.Len(t, rules, 2)
		require.Equal(t, "route policy", rules[1].Text)
	}
	require.Empty(t, instructions.TaskPaths("ignore "+path+" or '$root/../escape' or '.git/$config'"))
}

// Only a directory resolved by the pinned walk shares the old name.
// A bad rule file does not invalidate the directory's own identity.
func TestScopedRecoveredSpelling(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := scopedFile(t, root, "api/AGENTS.md", "\xff")
	other := scopedFile(t, root, "docs/AGENTS.md", "keep docs")
	scope := instructions.Scope{Root: root}
	known := []string{filepath.Dir(other)}
	want := "api/main.go"
	if _, err := os.Stat(filepath.Join(root, "API")); os.IsNotExist(err) {
		scopedFile(t, root, "API/AGENTS.md", "\xff")
		want = "API/main.go"
	}
	paths := []string{"API/main.go"}
	rules, err := scope.RefreshKnownTasks(paths, known, nil, nil)
	require.ErrorContains(t, err, "UTF-8")
	require.Equal(t, []string{want}, paths)
	require.Equal(t, []string{filepath.Dir(other)}, known)
	require.Len(t, rules, 1)
	require.Equal(t, "keep docs", rules[0].Text)
	require.NoError(t, os.Rename(filepath.Dir(file), filepath.Join(root, "parked")))
	if want != "API/main.go" {
		scopedFile(t, root, "API/AGENTS.md", "\xff")
	}
	paths[0] = "API/main.go"
	_, err = scope.RefreshKnownTasks(paths, known, nil, nil)
	require.ErrorContains(t, err, "UTF-8")
	require.Equal(t, "API/main.go", paths[0])
}

func TestScopedRememberedAncestors(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	parent := scopedFile(t, root, "api/AGENTS.md", "parent")
	child := scopedFile(t, root, "api/child/AGENTS.md", "child")
	sibling := scopedFile(t, root, "api/other/AGENTS.md", "sibling")
	scope := instructions.Scope{Root: root}
	checked := make(map[string]bool)

	// A repeated parent must leave the child's file budget intact.
	current, err := scope.RefreshKnownTasks([]string{"api/new.go"}, nil, nil, checked)
	require.NoError(t, err)
	require.Len(t, current, 1)
	require.Equal(t, parent, current[0].File)
	require.NoError(t, os.WriteFile(parent, []byte("\xff"), 0600))
	history, err := scope.RefreshKnownTasks([]string{"api/child/missing/x.go"}, []string{filepath.Dir(sibling)}, nil, checked)
	require.NoError(t, err)
	require.Len(t, history, 2)
	require.Equal(t, child, history[0].File)
	require.Equal(t, sibling, history[1].File)

	// A confirmed child alone does not stand for its parent.
	checked = map[string]bool{filepath.Dir(child): true}
	history, err = scope.RefreshKnownTasks([]string{"api/child/missing/x.go"}, []string{filepath.Dir(sibling)}, nil, checked)
	require.ErrorContains(t, err, "UTF-8")
	require.Len(t, history, 1)
	require.Equal(t, sibling, history[0].File)
	require.Contains(t, checked, filepath.Dir(parent))
	require.False(t, checked[filepath.Dir(parent)])
}

func TestScopeMatchesWorkspace(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "project")
	var empty instructions.Scope
	require.False(t, empty.MatchesWorkspace(path))
	missing := empty.Bind(path)
	require.False(t, missing.MatchesWorkspace(path))
	require.NoError(t, os.Mkdir(path, 0o700))
	require.False(t, missing.MatchesWorkspace(path))
	bound := empty.Bind(path)
	require.True(t, bound.MatchesWorkspace(path))
	require.NoError(t, os.Rename(path, path+"-moved"))
	require.NoError(t, os.Mkdir(path, 0o700))
	require.False(t, bound.MatchesWorkspace(path))
	require.True(t, bound.MatchesWorkspace(path+"-moved"))
}
