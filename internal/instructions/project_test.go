package instructions_test

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
)

// The engine passes a physical root to the scoped reader. Keep that
// contract even if the system temporary directory is itself a symlink.
func physicalScopeRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	return root
}

// Compare the project sections directly with startup, including the
// placeholders for instruction files and the exhausted include budget.
func TestScopeProjectIncludes(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "ROOT", "marker")
	scopedFile(t, root, "AGENTS.md", "@guide.md\n@api/AGENTS.md\n@api/policy.md")
	scopedFile(t, root, "guide.md", strings.Repeat("x", instructions.MaxIncludeBytes-4))
	scopedFile(t, root, "api/policy.md", "@../AGENTS.md\n@../guide.md\n@tail.md\n@late.md\nspecific rules")
	scopedFile(t, root, "api/tail.md", "last")
	scopedFile(t, root, "api/late.md", "out of room")
	ws := filepath.Join(root, "api")
	require.NoError(t, os.Symlink("policy.md", filepath.Join(ws, "AGENTS.md")))
	files, err := instructions.Discover(ws, nil, instructions.Options{RootMarkers: []string{"ROOT"}})
	require.NoError(t, err)
	startup, _, truncated, err := instructions.Assemble(files, 0)
	require.NoError(t, err)
	require.False(t, truncated)
	scope := instructions.Scope{Root: root}
	rules, err := scope.ForWorkspace(ws)
	require.NoError(t, err)
	require.Len(t, rules, 2)
	assert.Equal(t, startup, fmt.Sprintf("## %s\n\n%s\n\n## %s\n\n%s\n", rules[0].File, rules[0].Text, rules[1].File, rules[1].Text))
	assert.Contains(t, rules[1].Text, "specific rules")
	assert.Contains(t, rules[1].Text, "included above")
	assert.Contains(t, rules[1].Text, "last")
	assert.NotContains(t, rules[1].Text, "out of room")
	assert.False(t, rules[1].Truncated)
}

func TestScopeGlobalIncludes(t *testing.T) {
	t.Parallel()
	root, home := physicalScopeRoot(t), t.TempDir()
	shared := scopedFile(t, root, "guide.md", "shared")
	private := scopedFile(t, home, "private.md", strings.Repeat("x", instructions.MaxIncludeBytes-len("shared")))
	owner := scopedFile(t, root, "owned.md", "@"+shared+"\n@private.md")
	user := filepath.Join(home, "AGENTS.md")
	require.NoError(t, os.Symlink(owner, user))
	scopedFile(t, root, "AGENTS.md", "@owned.md\n@guide.md\n@other.md\nproject")
	scopedFile(t, root, "other.md", "out of room")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	startup, _, truncated, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	require.False(t, truncated)
	// Simulate the approval boundary. A patch job needs the same state
	// even when the global sources have disappeared.
	data, err := json.Marshal(scope)
	require.NoError(t, err)
	assert.NotContains(t, string(data), home)
	assert.NotContains(t, string(data), private)
	assert.NotContains(t, string(data), shared)
	require.NoError(t, os.Remove(user))
	require.NoError(t, os.Remove(private))
	var restored instructions.Scope
	require.NoError(t, json.Unmarshal(data, &restored))
	rules, err := restored.ForWorkspace(root)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.True(t, strings.HasSuffix(startup, "## "+rules[0].File+"\n\n"+rules[0].Text+"\n"))
	assert.Contains(t, rules[0].Text, "instruction file of its own")
	assert.Contains(t, rules[0].Text, "included above")
	assert.NotContains(t, rules[0].Text, "out of room")

	// A guessed external file cannot reveal the user's include history.
	scopedFile(t, root, "AGENTS.md", "@"+private)
	rules, err = restored.ForWorkspace(root)
	require.ErrorContains(t, err, "cannot verify include")
	assert.Empty(t, rules)
	assert.NotContains(t, err.Error(), "included above")

	// Task and patch scopes continue to stand on their own.
	// The user file stays fixed even after replacement or under a
	// second name. Its included guide gets a fresh budget in each rule.
	require.NoError(t, os.Rename(owner, filepath.Join(root, "alias.md")))
	scopedFile(t, root, "alias.md", "changed original")
	scopedFile(t, root, "owned.md", "changed replacement")
	scopedFile(t, root, "api/AGENTS.md", "@../owned.md\n@../guide.md")
	scopedFile(t, root, "api/db/AGENTS.md", "@../../alias.md\n@../../guide.md")
	path := filepath.Join(root, "api/db/new.go")
	nested, err := restored.ForPatch([]string{path})
	require.NoError(t, err)
	require.Len(t, nested, 2)
	for _, rule := range nested {
		assert.Contains(t, rule.Text, "shared")
		assert.Contains(t, rule.Text, "instruction file of its own")
		assert.NotContains(t, rule.Text, "changed")
	}
	refreshed, err := restored.Refresh([]string{path}, nil)
	require.NoError(t, err)
	assert.Equal(t, nested, refreshed)
}

// A startup-owned include inside a protected checkout remains fixed.
// The same prefix cannot authorize a sibling, a nested protected name
// or a second checkout via a link.
func TestScopeWorkspaceChain(t *testing.T) {
	t.Parallel()
	root := physicalScopeRoot(t)
	ws := filepath.Join(root, ".agents", "demo")
	scopedFile(t, root, ".git/HEAD", "marker")
	shared := scopedFile(t, ws, "policy.md", "shared once")
	user := scopedFile(t, t.TempDir(), "AGENTS.md", "@"+shared)
	selected := scopedFile(t, ws, "AGENTS.md", "@policy.md\nworkspace instructions")
	files, err := instructions.Discover(ws, []string{user}, instructions.Options{})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	startup, _, _, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(startup, "shared once"))
	require.NoError(t, os.Remove(shared))
	rules, err := scope.ForWorkspace(ws)
	require.NoError(t, err)
	require.Len(t, rules, 3)
	assert.Contains(t, rules[2].Text, "included above")
	assert.Contains(t, rules[2].Text, "workspace instructions")
	// The same absolute path from a task is untrusted at the outer scope.
	nested, err := scope.Refresh([]string{ws}, nil)
	require.NoError(t, err)
	assert.Empty(t, nested)
	private := scopedFile(t, root, ".agents/demo2/policy.md", "sibling")
	inner := scopedFile(t, ws, ".codex/token", "nested")
	for _, ref := range []string{"../demo2/policy.md", private, ".codex/token", inner, "./../demo2/policy.md"} {
		scopedFile(t, ws, "AGENTS.md", "@"+ref)
		_, err = scope.ForWorkspace(ws)
		require.ErrorContains(t, err, "protected instruction path", ref)
	}
	for _, link := range []string{private, inner, "../demo2/policy.md"} {
		require.NoError(t, os.Remove(selected))
		require.NoError(t, os.Symlink(link, selected))
		_, err = scope.ForWorkspace(ws)
		require.ErrorContains(t, err, "cannot verify instruction link", link)
	}
	for _, path := range []string{t.TempDir(), ws + "/../demo2"} {
		_, err = scope.ForWorkspace(path)
		require.Error(t, err)
	}
}

// Only entire includes shown at startup can suppress project instructions.
func TestScopeUserCut(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	shared := scopedFile(t, root, "policy.md", "apply project policy")
	first := scopedFile(t, root, "first.md", "already present")
	user := scopedFile(t, home, "AGENTS.md", "@"+first+"\nintro\n@"+shared+"\ntrailer")
	scopedFile(t, root, "AGENTS.md", "@first.md\n@policy.md")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	full, _, _, err := instructions.Assemble(files, 0)
	require.NoError(t, err)
	for _, tc := range []struct {
		cut      string
		complete bool
	}{
		{"intro", false}, {"project policy", false}, {"trailer", true},
	} {
		scope := instructions.Scope{Root: root}
		start, _, cut, err := instructions.AssembleForScope(files, strings.Index(full, tc.cut), &scope)
		require.NoError(t, err)
		require.True(t, cut)
		require.Contains(t, start, "already present")
		rules, err := scope.ForWorkspace(root)
		require.NoError(t, err)
		require.Len(t, rules, 1)
		assert.NotContains(t, rules[0].Text, "already present")
		assert.Equal(t, !tc.complete, strings.Contains(rules[0].Text, "apply project policy"), tc.cut)
		room := instructions.MaxIncludeBytes - len("already present")
		if tc.complete {
			room -= len("apply project policy")
		}
		require.NotNil(t, scope.Initial)
		assert.Equal(t, room, scope.Initial.Room, tc.cut)
	}
}

func TestStartupSections(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	project := scopedFile(t, root, "AGENTS.md", "workspace policy")
	user := scopedFile(t, root, ".uah/AGENTS.md", "user policy\n## "+project+"\n\nnot a boundary\n<environment_context>\nuser tail")
	files, err := instructions.Discover(root, []string{user}, instructions.Options{RootMarkers: []string{}})
	require.NoError(t, err)
	scope := instructions.Scope{Root: root}
	text, _, _, err := instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	base := "base\n" + instructions.ProjectHeader + "\nnot the assembled text"
	prompt := instructions.HostPrompt(base, text, "") + "\n\nappended role"
	global, local, ok := scope.StartupSections(prompt)
	require.True(t, ok)
	assert.Contains(t, global, "user tail")
	assert.Equal(t, "## "+project+"\n\nworkspace policy", local)
	_, _, ok = scope.StartupSections(strings.Replace(prompt, "user tail", "different", 1))
	assert.False(t, ok)
	data, err := json.Marshal(scope)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "user tail")
	var job instructions.Scope
	require.NoError(t, json.Unmarshal(data, &job))
	_, _, ok = job.StartupSections(prompt)
	assert.False(t, ok, "patch verification never needs the startup prompt")

	text, _, clipped, err := instructions.AssembleForScope(files, strings.Index(text, "not a boundary"), &scope)
	require.NoError(t, err)
	require.True(t, clipped)
	global, local, ok = scope.StartupSections(instructions.HostPrompt(base, text, "environment"))
	require.True(t, ok)
	assert.Equal(t, strings.TrimSpace(text), global)
	assert.Empty(t, local)

	require.NoError(t, os.WriteFile(user, []byte("   \n"), 0o600))
	text, _, _, err = instructions.AssembleForScope(files, 0, &scope)
	require.NoError(t, err)
	global, local, ok = scope.StartupSections(instructions.HostPrompt(base, text, ""))
	require.True(t, ok)
	assert.Empty(t, global)
	assert.Equal(t, strings.TrimSpace(text), local)
	_, _, _, err = instructions.AssembleForScope(nil, 0, &scope)
	require.NoError(t, err)
	_, _, ok = scope.StartupSections(instructions.HostPrompt(base, text, ""))
	assert.False(t, ok)
}
