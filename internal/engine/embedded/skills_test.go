package embedded_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/engine/embedded"
	"github.com/viktordanov/uah/internal/systemskills"
	"github.com/viktordanov/uah/internal/toolpolicy"
	"github.com/viktordanov/uah/testing/fakellm"
)

func writeSkill(t *testing.T, root, name, description string) {
	t.Helper()
	dir := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: "+name+"\ndescription: "+description+"\n---\n\nSteps.\n"), 0o600))
}

// TestEmbedded_CodexSkills offers skills from Codex's places: the project's
// .agents/skills wins over $CODEX_HOME/skills for the same name.
func TestEmbedded_CodexSkills(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "ok"})
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "release", "Cut a release from the project")
	writeSkill(t, filepath.Join(e.CodexHome, "skills"), "release", "The user's release steps")
	writeSkill(t, filepath.Join(e.CodexHome, "skills"), "triage", "Triage an issue")
	s, ev := e.open(t, e.embedded(), "")

	_, err := s.Submit("hi")
	require.NoError(t, err)
	ev.finished()

	req := e.llm.Requests()[0]
	assert.Contains(t, req.Tools, "SkillUse", "skills enable the runner's skill tool")
	assert.Contains(t, req.System+req.Tools["SkillUse"], "Cut a release from the project")
	assert.NotContains(t, req.System+req.Tools["SkillUse"], "The user's release steps")
	assert.Contains(t, req.System+req.Tools["SkillUse"], "Triage an issue")
}

// TestEmbedded_SystemSkills offers uah's system skills, written under
// ~/.uah/skills/.system, after every other folder: a skill of the same
// name elsewhere replaces one.
func TestEmbedded_SystemSkills(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "ok"})
	s, ev := e.open(t, e.embedded(), "")
	_, err := s.Submit("hi")
	require.NoError(t, err)
	ev.finished()

	req := e.llm.Requests()[0]
	assert.Contains(t, req.Tools, "SkillUse", "the system skills enable the skill tool")
	assert.Contains(t, req.System+req.Tools["SkillUse"], "uah-customization")
	want, err := systemskills.File("uah-customization")
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(config.Dir(), "skills", ".system", "uah-customization", "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got), "SkillUse reads the skill from this file")

	e2 := newEnv(t, fakellm.Reply{Text: "ok"})
	writeSkill(t, filepath.Join(e2.CodexHome, "skills"), "uah-customization", "Notes on uah from the user")
	s, ev = e2.open(t, e2.embedded(), "")
	_, err = s.Submit("hi")
	require.NoError(t, err)
	ev.finished()
	req = e2.llm.Requests()[0]
	assert.Contains(t, req.System+req.Tools["SkillUse"], "Notes on uah from the user")
	assert.NotContains(t, req.System+req.Tools["SkillUse"], "How uah itself works", "the user's skill replaces the system skill")
}

// TestEmbedded_SkillsListsTheMenu: Skills lists what a run in the
// workspace may load, for the "$" menu, a name in a more specific root
// first; none with skills off or a policy that refuses SkillUse.
func TestEmbedded_SkillsListsTheMenu(t *testing.T) {
	t.Parallel()

	e := newEnv(t)
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "release", "Cut a release from the project")
	writeSkill(t, filepath.Join(e.CodexHome, "skills"), "release", "The user's release steps")
	writeSkill(t, filepath.Join(e.CodexHome, "skills"), "triage", "Triage an issue")

	face := filepath.Join(e.CodexHome, "skills", "triage", "agents")
	require.NoError(t, os.MkdirAll(face, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(face, "openai.yaml"), []byte("interface:\n  display_name: \"Bug  Triage\"\n  short_description: \"Sort a bug report\"\n"), 0o600))

	got := e.embedded().Skills(e.Workspace)
	byName := map[string]engine.Skill{}
	for _, s := range got {
		byName[s.Name] = s
	}
	assert.Equal(t, engine.Skill{Name: "release", DisplayName: "Release", Description: "Cut a release from the project"}, byName["release"], "without agents/openai.yaml: the name as words")
	assert.Equal(t, engine.Skill{Name: "triage", DisplayName: "Bug Triage", Description: "Sort a bug report"}, byName["triage"], "Codex's interface names it")
	assert.Equal(t, "Customize uah", byName["uah-customization"].DisplayName, "the system skills too, with their own")

	off := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, NoSkills: true})
	assert.Empty(t, off.Skills(e.Workspace))
	denied := embedded.New(embedded.Config{StateDir: e.StateDir, Provider: "openai", Getenv: e.getenv, Tools: toolpolicy.Policy{Deny: []string{"SkillUse"}}})
	assert.Empty(t, denied.Skills(e.Workspace))
}

// TestEmbedded_SkillMentionLoadsTheSkill: a message that names a skill as
// "$name" gives the run the skill's SKILL.md, a developer message before
// it, as Codex does; a "$" word that names no skill loads nothing, the
// next run keeps the skill in its history without loading it again, and
// [tui] skill_mentions = false loads none.
func TestEmbedded_SkillMentionLoadsTheSkill(t *testing.T) {
	t.Parallel()

	e := newEnv(t, fakellm.Reply{Text: "ok"}, fakellm.Reply{Text: "ok"})
	writeSkill(t, filepath.Join(e.Workspace, ".agents", "skills"), "release", "Cut a release")
	s, ev := e.open(t, e.embedded(), "")
	_, err := s.Submit("cut it with $release, not $HOME")
	require.NoError(t, err)
	ev.finished()
	_, err = s.Submit("again")
	require.NoError(t, err)
	ev.finished()

	reqs := e.llm.Requests()
	require.Len(t, reqs[0].DeveloperTexts, 1)
	loaded := reqs[0].DeveloperTexts[0]
	assert.True(t, strings.HasPrefix(loaded, "<skill>\n<name>release</name>\n<path>"), loaded)
	assert.Contains(t, loaded, "Steps.\n</skill>")
	assert.Equal(t, []string{loaded}, reqs[1].DeveloperTexts, "once, in the history")

	off := newEnv(t, fakellm.Reply{Text: "ok"})
	writeSkill(t, filepath.Join(off.Workspace, ".agents", "skills"), "release", "Cut a release")
	s, ev = off.open(t, embedded.New(embedded.Config{StateDir: off.StateDir, Provider: "openai", Getenv: off.getenv, NoSkillMentions: true}), "")
	_, err = s.Submit("cut it with $release")
	require.NoError(t, err)
	ev.finished()
	assert.Empty(t, off.llm.Requests()[0].DeveloperTexts)
}
