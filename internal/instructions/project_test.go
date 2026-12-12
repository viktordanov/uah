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
	rules, err := scope.ForPaths([]string{ws}, true)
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
	root, home := t.TempDir(), t.TempDir()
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
	rules, err := restored.ForPaths([]string{root}, true)
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.True(t, strings.HasSuffix(startup, "## "+rules[0].File+"\n\n"+rules[0].Text+"\n"))
	assert.Contains(t, rules[0].Text, "instruction file of its own")
	assert.Contains(t, rules[0].Text, "included above")
	assert.NotContains(t, rules[0].Text, "out of room")

	// A guessed external file cannot reveal the user's include history.
	scopedFile(t, root, "AGENTS.md", "@"+private)
	rules, err = restored.ForPaths([]string{root}, true)
	require.ErrorContains(t, err, "cannot verify include")
	assert.Empty(t, rules)
	assert.NotContains(t, err.Error(), "included above")

	// Task and patch scopes continue to stand on their own.
	scopedFile(t, root, "api/AGENTS.md", "@../guide.md")
	scopedFile(t, root, "api/db/AGENTS.md", "@../../guide.md")
	path := filepath.Join(root, "api/db/new.go")
	nested, err := restored.ForPatch([]string{path})
	require.NoError(t, err)
	require.Len(t, nested, 2)
	for _, rule := range nested {
		assert.Contains(t, rule.Text, "shared")
	}
	refreshed, err := restored.Refresh([]string{path}, nil)
	require.NoError(t, err)
	assert.Equal(t, nested, refreshed)
}
