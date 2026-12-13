package instructions_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/instructions"
)

func TestTaskPathsTrailingWildcard(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "should not load")
	scopedFile(t, root, "api/pkg/AGENTS.md", "should not load either")
	scopedFile(t, root, "docs/AGENTS.md", "explicit task")
	for _, pattern := range []string{
		"api/?", "api/??", "api/pkg?", "api/pkg??", "api/pkg??.", "api/?!!", "@api/?", "@api/pkg??:",
		"[api/pkg??]", "[api/pkg]??", "**api/pkg**??", "**api/pkg??**", "api/pkg?:42", "api/pkg??#L3", "api/???/", "api/..?", "api/pkg*?",
	} {
		paths := instructions.TaskPaths("ignore " + pattern + " and inspect docs/overview.md.")
		assert.Equal(t, []string{"docs/overview.md"}, paths, pattern)
		rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
		require.NoError(t, err)
		assert.Len(t, rules, 1, pattern)
	}
}

func TestTaskPathsQuestionPunctuation(t *testing.T) {
	t.Parallel()
	for _, word := range []string{
		"api/pkg.", "api/pkg!", "api/pkg:42.", "@api/pkg,", "api/pkg#L8-L9.", "api/pkg;",
		"[api/pkg]?", "**api/pkg**?", "__api/pkg__?", "'api/pkg'?", "\x60api/pkg\x60?", "\"api/pkg\"?",
	} {
		assert.Equal(t, []string{"api/pkg"}, instructions.TaskPaths("Read "+word), word)
	}
	for _, quote := range []string{"'", "\"", "\x60"} {
		assert.Equal(t, []string{"api/pkg??"}, instructions.TaskPaths(quote+"api/pkg??"+quote+"?"))
	}
}

func TestTaskPathsTerminalRouteGroup(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "app/AGENTS.md", "parent rule")
	scopedFile(t, root, "app/(admin)/AGENTS.md", "admin rule")
	scopedFile(t, root, "app/(other)/AGENTS.md", "unrelated rule")
	for _, word := range []string{
		"app/(admin)", "@app/(admin).", "(app/(admin))", "app/(admin):13:2",
		"[route](app/(admin))", "[app/(admin)](app/(admin)#L3)", "**app/(admin)**",
	} {
		paths := instructions.TaskPaths("inspect " + word)
		require.Equal(t, []string{"app/(admin)"}, paths, word)
		rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
		require.NoError(t, err)
		require.Len(t, rules, 2)
		assert.Contains(t, rules[0].Text, "parent rule")
		assert.Contains(t, rules[1].Text, "admin rule")
	}
	assert.Equal(t, []string{"app/(auth)/(admin)", "(group)/(nested)/x", "(group)/(nested)", "app/(admin)/page.tsx", "[id]/(public)"},
		instructions.TaskPaths("app/(auth)/(admin), (group)/(nested)/x; (group)/(nested) app/(admin)/page.tsx [id]/(public)"))
	assert.Equal(t, []string{"docs/page", "app/(admin)", "pkg/name"},
		instructions.TaskPaths("[docs/page](app/(admin)) and [ordinary](pkg/name)"))
	assert.Equal(t, []string{"(admin)"}, instructions.TaskPaths("@(admin)"))
	assert.Empty(t, instructions.TaskPaths("https://example.test/app/(admin) app/(admin)/../other app/(*)"))
}

func TestTaskPathsQuotedDoubleSlash(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "fixtures/http:/example/AGENTS.md", "local fixture")
	scopedFile(t, root, "fixtures/http:/example/file.json", "{}")
	const path = "fixtures/http://example/file.json"
	for _, quote := range []string{"\"", "'", "\x60"} {
		paths := instructions.TaskPaths("inspect " + quote + path + quote)
		require.Equal(t, []string{path}, paths)
		rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
		require.NoError(t, err)
		require.Len(t, rules, 3)
		assert.Empty(t, rules[0].File)
		assert.Empty(t, rules[1].File)
		assert.Equal(t, "local fixture", rules[2].Text)
	}
	assert.Empty(t, instructions.TaskPaths("ignore https://example/file.json "+path))
	assert.Empty(t, instructions.TaskPaths("ignore 'fixtures/http://example/../escape' '.git/http://example/x'"))
}

func TestTaskPathsURLPunctuation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	scopedFile(t, root, "api/AGENTS.md", "unrelated rule")
	scopedFile(t, root, "api/main.go", "source")
	scopedFile(t, root, "docs/AGENTS.md", "requested rule")
	for _, url := range []string{
		"https://example.test/search;api/main.go",
		"https://example.test/a,api/main.go",
		"https://example.test/?q=read,api/main.go#L1",
		"https://example.test/a(api/main.go)",
		"[website](https://example.test/a;api/main.go)",
		"<custom+ssh://example.test/path,api/main.go>",
		"src=https://example.test/a,b;api/main.go",
	} {
		paths := instructions.TaskPaths("see " + url + " and edit docs/page.md")
		assert.Equal(t, []string{"docs/page.md"}, paths, url)
		rules, err := (instructions.Scope{Root: root}).ForPaths(paths)
		require.NoError(t, err)
		if assert.Len(t, rules, 1, url) {
			assert.Equal(t, "requested rule", rules[0].Text)
		}
	}
	assert.Equal(t, []string{"api/main.go", "docs/page.md"}, instructions.TaskPaths("api/main.go,docs/page.md"))
}

func TestTaskPathsFileMention(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"_dir/file_", "dir/name.", "space here/\"file'" + "\x60", "dir/\\name", "my $release/ @docs:uri", "app/(admin)/[id]"} {
		text := instructions.FileMention(path)
		require.Equal(t, []string{path}, instructions.TaskPaths("see "+text))
		require.NotContains(t, text, "$release")
		require.NotContains(t, text, "@docs:")
	}
	for _, path := range []string{"../other/file", ".git/config", "folder/\nfile"} {
		require.Empty(t, instructions.TaskPaths(instructions.FileMention(path)))
	}
	require.Equal(t, "src/main.go", instructions.FileMention("src/main.go"))
	require.Equal(t, "main.go", instructions.FileMention("main.go"))
}

func TestTaskPathsUTF8(t *testing.T) {
	t.Parallel()
	// A well-formed submission can still mention invalid bytes via
	// quoted escapes. Keep the neighboring names, including UTF-8 bytes.
	text := `@"\xff/main.go" @"\303\251/main.go" @"src/\xc3" docs/help.md`
	require.Equal(t, []string{"é/main.go", "docs/help.md"}, instructions.TaskPaths(text))
	require.Empty(t, instructions.TaskPaths("bad\xff/main.go"))
	require.Empty(t, instructions.TaskPaths(instructions.FileMention("bad\xff/main.go")))
}

func TestTaskPathsUnicodeSpace(t *testing.T) {
	t.Parallel()
	for _, space := range []string{"\u00a0", "\u2003", "\u2028", "\u2029", "\u3000", "\u0085", "\v"} {
		text := "edit" + space + "api/main.go" + space + "https://example.test/a" + space + "app/(admin)" + space + "docs/help.md"
		assert.Equal(t, []string{"api/main.go", "app/(admin)", "docs/help.md"}, instructions.TaskPaths(text), "%q", space)
	}
	const path = "my\u00a0package/main.go"
	for _, quoted := range []string{"\"" + path + "\"", instructions.FileMention(path)} {
		assert.Equal(t, []string{path}, instructions.TaskPaths("see\u2009"+quoted))
	}
}
