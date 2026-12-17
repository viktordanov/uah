package instructions_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
)

// Each source is read in its own directory, including omitted parents.
// Only a verified digest crosses the cutoff, never their hidden text.
func TestScopedTailVerification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, main, outer string
		limit             int
	}{
		{"after cutoff", "visible\n@docs/outer.md\n", "@policy.md", 7},
		{"partial directive", "visible\n@docs/outer.md", "@policy.md", 17},
		{"line cut early", "12345678901234567890\n@docs/outer.md\nend", "@policy.md", 35},
		{"inside large include", "@docs/outer.md", strings.Repeat("x", instructions.MaxIncludeBytes) + "\n@policy.md", 0},
		{"budget exactly full", "@large.md\n@docs/outer.md", "@policy.md", 0},
		{"budget exceeded", "@larger.md\n@docs/outer.md", "@policy.md", 0},
		{"fence crosses cutoff", "~~~example\n@ignored\n~~~\n@docs/outer.md", "  @policy.md\t\r\n", 12},
		{"split at chunk", strings.Repeat("x", (32<<10)-4) + "\n@docs/outer.md", "@policy.md", 7},
		{"unicode split", strings.Repeat("x", (32<<10)-2) + "\n\u2003@docs/outer.md", "@policy.md\u00a0", 7},
		{"fence split", strings.Repeat("x", (32<<10)-2) + "\n~~~\n@missing.md\n~~~\n@docs/outer.md", "@policy.md", 7},
		{"end on chunk", "@docs/outer.md" + strings.Repeat(" ", (32<<10)-len("@docs/outer.md")), "@policy.md", 7},
		{"long line", strings.Repeat(" ", 65535) + "@docs/outer.md" + strings.Repeat("\t", 65535), "@policy.md", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			scope := instructions.Scope{Root: root, MaxBytes: tc.limit}
			scopedFile(t, root, "api/AGENTS.md", tc.main)
			scopedFile(t, root, "api/large.md", strings.Repeat("x", instructions.MaxIncludeBytes))
			scopedFile(t, root, "api/larger.md", strings.Repeat("x", instructions.MaxIncludeBytes+1))
			scopedFile(t, root, "api/docs/outer.md", tc.outer)
			scopedFile(t, root, "api/policy.md", "wrong directory")
			scopedFile(t, root, "ok/AGENTS.md", "ok")
			targets := []string{filepath.Join(root, "api/new.go")}
			_, err := scope.ForPatch(targets)
			assert.ErrorContains(t, err, "policy.md")
			partial, err := scope.Refresh([]string{"api/new.go", "ok/new.go"}, nil)
			assert.Error(t, err)
			if assert.Len(t, partial, 1) {
				assert.Equal(t, "ok", partial[0].Text)
			}
			read := func() instructions.Rule {
				t.Helper()
				rules, err := scope.ForPatch(targets)
				require.NoError(t, err)
				require.Len(t, rules, 1)
				return rules[0]
			}
			file := scopedFile(t, root, "api/docs/policy.md", "hidden original")
			before := read()
			assert.NotContains(t, before.Text, "hidden original")
			scopedFile(t, root, "api/policy.md", "unrelated mutation")
			assert.Equal(t, before, read())
			scopedFile(t, root, "api/docs/policy.md", "hidden revision")
			after := read()
			assert.Equal(t, before.Text, after.Text)
			assert.NotEqual(t, before.Version, after.Version)
			scopedFile(t, root, "api/docs/policy.md", "\xff")
			_, err = scope.ForPatch(targets)
			assert.ErrorContains(t, err, "UTF-8")
			require.NoError(t, os.Remove(file))
			outside := scopedFile(t, t.TempDir(), "policy.md", "untrusted")
			require.NoError(t, os.Symlink(outside, file))
			_, err = scope.ForPatch(targets)
			assert.ErrorContains(t, err, "instruction link")
		})
	}
}

func TestScopedTailSyntax(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	pad := strings.Repeat(" ", 65536)
	for _, tail := range []string{
		"~~~\n@missing.md\n~~~", "@team please review", "@team" + pad + "please review",
		"\x60\x60\x60\n@missing.md", "foo@example.org", "@", pad + "ordinary" + pad + "@word",
		strings.Repeat("x", 65535) + "\n\x60\x60\x60\n@missing.md",
		"@very" + strings.Repeat("long", 65536) + " prose",
	} {
		scopedFile(t, root, "AGENTS.md", "show\n"+tail)
		rules, err := scope.ForWorkspace(root)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		require.Equal(t, "show", rules[0].Text)
	}
	for _, ref := range []string{".git/config", "missing/../policy.md", strings.Repeat("x", 4097), "../outside"} {
		scopedFile(t, root, "AGENTS.md", "show\n@"+ref)
		_, err := scope.ForWorkspace(root)
		assert.ErrorContains(t, err, "include")
	}
}

// A verification-only read must not claim the path, its physical aliases,
// or any of the later visible project's include budget.
func TestScopedTailDoesNotOwnVisibleInclude(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 256}
	scopedFile(t, root, "AGENTS.md", "root\n"+strings.Repeat(" ", 260)+"@api/guide.md")
	scopedFile(t, root, "api/AGENTS.md", "@alias.md")
	guide := scopedFile(t, root, "api/guide.md", "verified then shown")
	require.NoError(t, os.Link(guide, filepath.Join(root, "api/alias.md")))
	read := func() []instructions.Rule {
		t.Helper()
		rules, err := scope.ForWorkspace(filepath.Join(root, "api"))
		require.NoError(t, err)
		require.Len(t, rules, 2)
		require.Equal(t, "root", rules[0].Text)
		return rules
	}
	initial := read()
	require.Contains(t, initial[1].Text, "verified then shown")
	scopedFile(t, root, "api/guide.md", "new shared guidance")
	updated := read()
	require.Contains(t, updated[1].Text, "new shared guidance")
	assert.NotEqual(t, initial[0].Version, updated[0].Version)
}

func TestScopedTailDepthAndBytes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	scopedFile(t, root, "AGENTS.md", "root\n@1\n@AGENTS.md")
	for i := 1; i <= instructions.MaxIncludeDepth; i++ {
		scopedFile(t, root, fmt.Sprint(i), fmt.Sprintf("@%d\n@1", i+1))
	}
	_, err := scope.ForWorkspace(root)
	require.NoError(t, err, "a missing include beyond the depth limit is never opened")
	// Seeing a source at the depth limit cannot skip its children
	// when another edge reaches it by a shorter path.
	scopedFile(t, root, "AGENTS.md", "root\n@1\n@5")
	_, err = scope.ForWorkspace(root)
	require.ErrorContains(t, err, "6")
	leaf := scopedFile(t, root, "6", "leaf")
	require.NoError(t, os.Truncate(leaf, 8<<20))
	_, err = scope.ForWorkspace(root)
	require.ErrorContains(t, err, "verification limit")
}

func TestScopedTailWorkLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	var text strings.Builder
	text.WriteString("root\n")
	for i := range 16385 {
		fmt.Fprintf(&text, "@empty%d\n", i)
	}
	scopedFile(t, root, "AGENTS.md", text.String())
	_, err := scope.ForWorkspace(root)
	require.ErrorContains(t, err, "include limit")
	scopedFile(t, root, "AGENTS.md", "root\n"+strings.Repeat("@empty\n", 20000))
	scopedFile(t, root, "empty", "")
	_, err = scope.ForWorkspace(root)
	require.NoError(t, err, "repeated references do not require new reads")
}

func TestScopedTailRelativeAliases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	var text strings.Builder
	text.WriteString("root\n")
	// Every alias shares one inode, but @local.md means a different file.
	// Reading the common descendant for each route would exceed 8 MiB.
	parent := scopedFile(t, root, "outer.md", "@local.md\n@../common.md\n@.././common.md\n")
	scopedFile(t, root, "common.md", strings.Repeat("x", 1<<20))
	for i := range 12 {
		dir := fmt.Sprintf("area%d", i)
		fmt.Fprintf(&text, "@%s/alias.md\n", dir)
		local := scopedFile(t, root, dir+"/local.md", "rules for "+dir)
		require.NoError(t, os.Link(parent, filepath.Join(filepath.Dir(local), "alias.md")))
	}
	scopedFile(t, root, "AGENTS.md", text.String())
	before, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	scopedFile(t, root, "area11/local.md", "new sibling rule")
	after, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, before, 1)
	require.Len(t, after, 1)
	assert.Equal(t, before[0].Text, after[0].Text)
	assert.NotEqual(t, before[0].Version, after[0].Version)
}

func TestScopedTailSharedWorkLimit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	var text strings.Builder
	text.WriteString("root\n")
	for i := range 8193 {
		fmt.Fprintf(&text, "@empty%d\n", i)
	}
	// Project files are selected together. Each alone fits, but the
	// same names in two different directories require separate checks.
	scopedFile(t, root, "AGENTS.md", text.String())
	scopedFile(t, root, "api/AGENTS.md", text.String())
	_, err := scope.ForWorkspace(filepath.Join(root, "api"))
	require.ErrorContains(t, err, "include limit")
}

func TestScopedTailAfterVisibleAlias(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 512}
	scopedFile(t, root, "AGENTS.md", "@a/outer.md\n"+strings.Repeat(" ", 512)+"@b/outer.md")
	parent := scopedFile(t, root, "a/outer.md", "@local.md")
	scopedFile(t, root, "a/local.md", "visible rule")
	leaf := scopedFile(t, root, "b/local.md", "hidden rule")
	require.NoError(t, os.Link(parent, filepath.Join(root, "b/outer.md")))
	before, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, before, 1)
	require.Contains(t, before[0].Text, "visible rule")
	require.NotContains(t, before[0].Text, "hidden rule")
	scopedFile(t, root, "b/local.md", "new hidden rule")
	after, err := scope.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, after, 1)
	assert.NotEqual(t, before[0].Version, after[0].Version)
	require.NoError(t, os.Remove(leaf))
	_, err = scope.ForWorkspace(root)
	assert.ErrorContains(t, err, "local.md")
}

func TestScopedTailShallowerThanVisible(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scope := instructions.Scope{Root: root, MaxBytes: 512}
	scopedFile(t, root, "AGENTS.md", "@1\n"+strings.Repeat(" ", 512)+"@5")
	for i := 1; i <= instructions.MaxIncludeDepth; i++ {
		scopedFile(t, root, fmt.Sprint(i), fmt.Sprintf("@%d", i+1))
	}
	_, err := scope.ForWorkspace(root)
	require.ErrorContains(t, err, "6")
}

func TestScopedTailStartupOwner(t *testing.T) {
	t.Parallel()
	root := physicalScopeRoot(t)
	user := scopedFile(t, root, "user.md", "@fixed.md")
	fixed := scopedFile(t, root, "fixed.md", "frozen at startup")
	scopedFile(t, root, "AGENTS.md", "root\n@user.md\n@fixed.md")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root, MaxBytes: 4}
	prompt, _, _, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	require.Contains(t, prompt, "frozen at startup")
	require.NoError(t, os.Remove(fixed))
	require.NoError(t, os.Remove(user))
	rules, err := scope.ForWorkspace(root)
	require.NoError(t, err, "hidden directives must not reopen startup-owned files")
	require.Len(t, rules, 1)
	require.Equal(t, "root", rules[0].Text)
}
