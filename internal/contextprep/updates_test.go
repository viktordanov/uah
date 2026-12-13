package contextprep_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/contextprep"
)

func TestProjectBody(t *testing.T) {
	t.Parallel()
	body := "first\n" + contextprep.Update(contextprep.DirectoryPrefix+"docs", "quoted") + "\nlast"
	text := contextprep.Update(contextprep.InstructionsTopic, body)
	got, ok := contextprep.ProjectBody(text)
	require.True(t, ok)
	assert.Equal(t, body, got)
	for _, invalid := range []string{contextprep.WithdrawRules(), text[:len(text)-1], contextprep.Update(contextprep.WorkspaceTopic, body)} {
		_, ok = contextprep.ProjectBody(invalid)
		assert.False(t, ok)
	}
}

func TestRecentCorrections(t *testing.T) {
	t.Parallel()
	var recent contextprep.Recent
	recent.Add("unrelated", 0)
	recent.Add(contextprep.Update(contextprep.WorkspaceTopic, "first checkout"), 1)
	recent.Add(contextprep.Update(contextprep.WorkspaceTopic, "second checkout"), 2)
	recent.Add(contextprep.Update(contextprep.SandboxTopic, "read only"), 3)
	recent.Add(contextprep.Update("unrecognized", "never retained"), 4)
	for i, dir := range []string{"a", "b", "a", "c"} {
		recent.Add(contextprep.Update(contextprep.DirectoryPrefix+dir, strings.Repeat("x", 28000)), 5+i)
	}
	assert.Equal(t, 9, recent.AfterDrop())
	assert.Equal(t, map[string]int{
		contextprep.WorkspaceTopic: 2, contextprep.SandboxTopic: 3,
		contextprep.DirectoryPrefix + "a": 7, contextprep.DirectoryPrefix + "c": 8,
	}, recent.Indices())
}

func TestCheckoutDistinguishesDetachedCommits(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	for _, name := range []string{"ordinary", "work\ntree\n"} {
		t.Run(name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			workspace := filepath.Join(root, name)
			require.NoError(t, os.Mkdir(workspace, 0o700))
			checkCheckout(t, workspace)
		})
	}
}

func checkCheckout(t *testing.T, workspace string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", workspace, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgSign=false"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	run("init", "-q", "-b", "main")
	unborn := contextprep.CurrentCheckout(t.Context(), workspace)
	assert.Equal(t, "main", unborn.Branch)
	assert.Equal(t, workspace, unborn.Root)
	assert.Equal(t, filepath.Join(workspace, ".git"), unborn.GitDir)
	run("commit", "-q", "--allow-empty", "-m", "first")
	assert.Equal(t, unborn, contextprep.CurrentCheckout(t.Context(), workspace), "an ordinary commit on the same branch adds nothing")
	run("checkout", "-q", "--detach", "HEAD")
	detached := contextprep.CurrentCheckout(t.Context(), workspace)
	assert.Contains(t, detached.Branch, "(detached)")
	run("commit", "-q", "--allow-empty", "-m", "second")
	assert.NotEqual(t, detached.Branch, contextprep.CurrentCheckout(t.Context(), workspace).Branch)
}

func TestRecentWithdrawRules(t *testing.T) {
	t.Parallel()
	var recent contextprep.Recent
	directory := contextprep.DirectoryPrefix + "api"
	for i, topic := range []string{contextprep.WorkspaceTopic, contextprep.SandboxTopic, contextprep.InstructionsTopic, directory, contextprep.InstructionCheckTopic, contextprep.ProjectCheckTopic} {
		recent.Add(contextprep.Update(topic, "before"), i)
	}
	dropped := recent.Add(contextprep.WithdrawRules(), 6)
	assert.ElementsMatch(t, []string{directory, contextprep.InstructionCheckTopic, contextprep.ProjectCheckTopic}, dropped)
	assert.Equal(t, map[string]int{contextprep.WorkspaceTopic: 0, contextprep.SandboxTopic: 1, contextprep.InstructionsTopic: 6}, recent.Indices())
	assert.Equal(t, 7, recent.AfterDrop())
	recent.Add(contextprep.Update(contextprep.InstructionsTopic, "enabled again"), 10)
	assert.Equal(t, 11, recent.AfterDrop(), "skip tasks from the disabled interval")
	recent.Add(contextprep.Update(directory, "new"), 11)
	assert.Equal(t, 11, recent.Indices()[directory])
}

func TestRecentFailedReenable(t *testing.T) {
	t.Parallel()
	for _, topic := range []string{contextprep.ProjectCheckTopic, contextprep.InstructionCheckTopic, contextprep.DirectoryPrefix + "api"} {
		r := contextprep.NewRecent(true)
		r.Add(contextprep.Update(contextprep.SandboxTopic, "ignore"), 1)
		assert.Zero(t, r.AfterDrop())
		assert.True(t, r.Omitted())
		r.Add(contextprep.Update(topic, "enabled"), 4)
		assert.Equal(t, 5, r.AfterDrop(), topic)
		assert.False(t, r.Omitted())
		r.Add(contextprep.Update(contextprep.InstructionsTopic, "verified later"), 6)
		assert.Equal(t, 5, r.AfterDrop(), "a successful check must not discard paths after the failed check")
		r.Add(contextprep.WithdrawRules(), 7)
		assert.True(t, r.Omitted())
		r.Add(contextprep.Update(topic, "enabled again"), 9)
		assert.Equal(t, 10, r.AfterDrop(), topic)
	}
}

func TestCheckoutBranchBytes(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	output, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").CombinedOutput()
	require.NoError(t, err, string(output))
	for _, name := range []string{"feature/\xff", "feature/\xfe", "feature/пример"} {
		c := contextprep.Checkout{Workspace: root, Root: root, Branch: name}
		start := (contextprep.Workspace{}).Prepare(t.Context(), contextprep.Facts{Workspace: root, Checkout: &c})
		for _, text := range []string{start, c.Correction()} {
			assert.True(t, utf8.ValidString(text))
			if utf8.ValidString(name) {
				assert.Contains(t, text, "Git branch: "+name)
			} else {
				assert.Contains(t, text, "feature/\\x")
			}
		}
	}
}
