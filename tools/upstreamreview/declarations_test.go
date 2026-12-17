package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUpstreamIgnoresInactiveToolNames(t *testing.T) {
	for _, surround := range []string{
		"/*\n%s\n*/",
		"/* outer\n/* nested */\n%s\n*/",
		"let docs = r##\"\n%s\n\"##;",
		"let docs = \"example\n%s\n\";",
	} {
		f := newFixture(t)
		old := strings.Replace(surround, "%s", shellDecl, 1)
		f.next[shellFile] = []byte(old + "\n  name: \"run_command\".to_string(),\n")
		e := f.review(t, 1).Queue[2]
		require.Equal(t, "tool_renamed", e.Issues[0].Code, surround)
		require.Equal(t, "run_command", e.Changes[0].Candidate)
	}
}

func TestUpstreamReportsDiffForBlockedText(t *testing.T) {
	for _, issue := range []string{"local_drift", "missing_test", "adaptation", "reference_drift"} {
		t.Run(issue, func(t *testing.T) {
			f := newFixture(t)
			f.next[modelFile] = []byte(strings.ReplaceAll(string(f.next[modelFile]), "Old ending.", "New ending."))
			switch issue {
			case "reference_drift":
				write(t, filepath.Join(f.root, "internal/reference.md"), []byte("replaced"))
			case "local_drift":
				write(t, filepath.Join(f.root, "internal/local.md"), []byte("changed locally"))
			case "missing_test":
				f.m.Assets[0].WireTest = "internal/gone_test.go#TestMissing"
			case "adaptation":
				f.m.Assets[0].Keep = []string{"absent"}
			}
			e := f.review(t, 1).Queue[0]
			require.Equal(t, issue, e.Issues[0].Code)
			require.Contains(t, e.UpstreamDiff, "-Old ending.")
			require.Empty(t, e.PreviewSHA)
			require.Empty(t, e.PreviewDiff)
			require.Empty(t, e.Reapply)
			require.NotContains(t, f.invoke(t, 1, "--json"), "diff --git")
		})
	}
}

func TestUpstreamQuestionDeclarationDrift(t *testing.T) {
	m, err := parseManifest(defaultManifest)
	require.NoError(t, err)
	for _, change := range []string{"constant", "registration"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			defer root.Close()
			for _, a := range m.Assets {
				if a.ID != "question-tool" {
					continue
				}
				for _, file := range []string{a.Local, "internal/engine/question.go", strings.Split(a.WireTest, "#")[0]} {
					data := string(read(t, filepath.Join("../..", file)))
					if change == "constant" {
						data = strings.Replace(data, `const QuestionToolName = "request_user_input"`, `const QuestionToolName = "renamed" // request_user_input`, 1)
					}
					if change == "registration" {
						data = strings.Replace(data, `Name: engine.QuestionToolName,`, `Name: "renamed",`, 1)
					}
					write(t, filepath.Join(dir, file), []byte(data))
				}
				source := []byte(a.Selector + "\n")
				e, err := a.compare(t.Context(), root, source, source, true)
				require.NoError(t, err)
				require.Equal(t, blocked, e.Status)
				require.Equal(t, "adaptation", e.Issues[0].Code)
				return
			}
			t.Fatal("missing question-tool asset")
		})
	}
}

func TestUpstreamReturnedRegistrations(t *testing.T) {
	const enabled = `package wire
import (
 lists "slices"
 "github.com/viktordanov/uah-core/run/core"
 builtin "github.com/viktordanov/uah-core/harness/tool"
)
func toolNames(input core.Request, skills bool) []string {
 enabled := []string{builtin.BashName, builtin.ViewImageName}
 if skills {
  enabled = append(enabled, builtin.SkillUseName)
 }
 return lists.DeleteFunc(enabled, func(key string) bool { return lists.Contains(input.DisallowedTools, key) })
}`
	for _, test := range []struct {
		name     string
		builtin  bool
		from, to string
	}{
		{"enabled aliases", true, "", ""},
		{"registry aliases", false, "", ""},
		{"exclusion list", true, "enabled := []string{builtin.BashName, builtin.ViewImageName}", `excluded := []string{builtin.BashName}
 input.DisallowedTools = append(input.DisallowedTools, excluded...)
 enabled := []string{builtin.ViewImageName}`},
		{"filtered away", true, "input.DisallowedTools", "[]string{builtin.BashName}"},
		{"different result", true, "DeleteFunc(enabled,", "DeleteFunc([]string{builtin.ViewImageName},"},
		{"duplicate enabled", true, "builtin.ViewImageName", "builtin.BashName"},
		{"discarded declaration", false, "list = append", "_ = append"},
		{"shadowed result", false, "list = append(list, reg.Definition{Tool: msg.Tool{Name: tools.Tool}})", "list := append(list, reg.Definition{Tool: msg.Tool{Name: tools.Tool}}); _ = list"},
		{"unreachable", false, "if r.offered", "if false"},
		{"wrong offer flag", false, "if r.offered", "if r.t.offered"},
		{"other slice", false, "return list", "return r.Registry.StaticDefinitions()"},
		{"overwritten", false, "return list", "list = nil; return list"},
		{"nested literal", false, "msg.Tool{Name: tools.Tool}", `func() msg.Tool { _ = msg.Tool{Name: tools.Tool}; return msg.Tool{} }()`},
		{"wrong package", false, "uah-core/harness/tool", "uah/internal/tool"},
		{"shadowed package", false, `type registry struct{ reg.Registry; offered bool }
func (r registry) StaticDefinitions() []reg.Definition {
 list := r.Registry.StaticDefinitions()
 if r.offered`, `const copied = tools.Tool
type registry struct{ reg.Registry; offered bool; Tool string }
func (tools registry) StaticDefinitions() []reg.Definition {
 list := tools.Registry.StaticDefinitions()
 if tools.offered`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			f.m.Assets = f.m.Assets[2:3]
			a := &f.m.Assets[0]
			path := filepath.Join(f.root, a.Registration)
			source := string(read(t, path))
			if test.builtin {
				a.LocalSymbol = coreBash
				a.Receiver, a.Constructor = "", ""
				source = enabled
			}
			if test.from == "" {
				write(t, path, []byte(source))
				require.Equal(t, unchanged, f.review(t, 0).Queue[0].Status)
				return
			}
			require.Equal(t, 1, strings.Count(source, test.from))
			write(t, path, []byte(strings.Replace(source, test.from, test.to, 1)))
			e := f.review(t, 1).Queue[0]
			require.Equal(t, blocked, e.Status)
			require.Equal(t, "adaptation", e.Issues[0].Code)
			require.Contains(t, e.Issues[0].Detail, "missing registration")
		})
	}
}

func TestUpstreamRegistrationReceivers(t *testing.T) {
	m, err := parseManifest(defaultManifest)
	require.NoError(t, err)
	for _, a := range m.Assets {
		if a.Kind != "tool" {
			continue
		}
		t.Run(a.ID, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			require.NoError(t, err)
			defer root.Close()
			src := string(read(t, filepath.Join("../..", a.Registration)))
			check := func(content string, ok bool) {
				t.Helper()
				write(t, filepath.Join(dir, a.Registration), []byte(content))
				err := a.localTool(root)
				if ok {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "missing registration")
				}
			}
			if a.LocalSymbol == coreBash {
				legacy := src + "\ntype legacy struct{}\n"
				check(legacy+"func (legacy) toolNames() {}\n", true)
				check(strings.Replace(legacy, "func toolNames(", "func (legacy) toolNames(", 1), false)
				return
			}
			file, _, _ := strings.Cut(a.LocalSymbol, "#")
			write(t, filepath.Join(dir, file), read(t, filepath.Join("../..", file)))
			typ := a.Receiver
			require.NotEmpty(t, typ)
			field, arg, constructor := "offered", "offered", "withPatch"
			if typ == "questionRegistry" {
				field, arg, constructor = "t", "t", "withQuestions"
			}
			init := "return " + typ + "{Registry: r, " + field + ": " + arg
			require.Contains(t, src, init)
			check(src, true)
			check(strings.Replace(src, init, "return r // "+init, 1), false)
			check(strings.Replace(src, init, "return "+typ+"{Registry: r", 1), false)
			check(strings.Replace(src, init, "return "+typ+"{Registry: nil, "+field+": "+arg, 1), false)
			check(strings.Replace(src, init, init+"Missing", 1), false)
			check(strings.Replace(src, "func "+constructor+"(", "func legacyBuilder(", 1), false)
			check(strings.Replace(src, init, "if true { return r }; "+init, 1), false)
			method := "func (r " + typ + ") StaticDefinitions()"
			require.Contains(t, src, method)
			legacy := src + "\ntype legacy " + typ + "\n"
			check(strings.Replace(legacy, method, "func (r legacy) StaticDefinitions()", 1), false)
			check(legacy+"func (legacy) StaticDefinitions() {}\n", true)
			check(strings.Replace(src, method, "func (r ("+typ+")) StaticDefinitions()", 1), true)
			check(strings.Replace(src, method, "func (r *"+typ+") StaticDefinitions()", 1), false)
			check(src+"\nfunc ("+typ+") StaticDefinitions() {}\n", false)
		})
	}
}

func TestUpstreamValidatesReceiver(t *testing.T) {
	a := newFixture(t).m.Assets[2]
	for _, bad := range []string{"", "_", "*registry", "pkg.registry"} {
		a.Receiver = bad
		require.ErrorContains(t, a.validate(), "receiver")
	}
	a.Receiver = "registry"
	for _, bad := range []string{"", "_", "pkg.withPatch"} {
		a.Constructor = bad
		require.ErrorContains(t, a.validate(), "constructor")
	}
	a.LocalSymbol = coreBash
	require.ErrorContains(t, a.validate(), "standalone")
}
