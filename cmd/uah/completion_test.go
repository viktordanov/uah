package main_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompletionScripts(t *testing.T) {
	t.Parallel()
	for shell, want := range map[string]string{"bash": "complete", "zsh": "#compdef uah", "fish": "complete -c uah"} {
		res := uah(t, "completion", shell)
		require.Equal(t, 0, res.code, res.stderr)
		assert.Contains(t, res.stdout, want, shell)
	}
}

func TestCompletionValues(t *testing.T) {
	t.Parallel()
	efforts := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	for args, want := range map[string][]string{
		"--effort":                 efforts,
		"run -e":                   efforts,
		"exec --effort high -e":    efforts,
		"exec -effort":             efforts,
		"run --sandbox":            {"read-only", "workspace-write"},
		"run --ask":                {"on-request", "never"},
		"exec --subagents":         {"on", "off"},
		"review --model-verbosity": {"low", "medium", "high"},
		"--provider":               {"openai", "openai-codex", "openrouter", "fireworks", "ollama"},
		"config --log-level":       {"debug", "error", "info", "warn"},
	} {
		res := uah(t, append(strings.Fields(args), "--generate-shell-completion")...)
		require.Equal(t, 0, res.code, res.stderr)
		assert.Equal(t, want, strings.Fields(res.stdout), args)
	}
	res := uah(t, "--generate-shell-completion")
	assert.Contains(t, res.stdout, "resume:", "commands complete at the top")
}

func TestCompletionSessionIDs(t *testing.T) {
	t.Parallel()
	e, env := fakeEnv(t)
	res := uahWith(t, env, "", "run", "-C", e.Workspace, "hello")
	require.Equal(t, 0, res.code, res.stderr)

	ids := uahWith(t, env, "", "sessions", "show", "--generate-shell-completion")
	require.Equal(t, 0, ids.code, ids.stderr)
	assert.Len(t, strings.Fields(ids.stdout), 1)
	flag := uahWith(t, env, "", "--session", "--generate-shell-completion")
	assert.Equal(t, ids.stdout, flag.stdout)
}

func TestCompletionFlagChoices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ args, want string }{
		{"sessions prune --", "--state-dir --json --caches --scratch --usage-items --older-than --budget --dry-run --delete --details --bytes --help"},
		{"sessions prune --scratch --", "--state-dir --json --older-than --dry-run --delete --details --bytes --help"},
		{"sessions --json prune --usage-items --dry-run --older-than=7d --", "--state-dir --details --bytes --help"},
		{"--state-dir . sessions prune --caches --delete --", "--json --older-than --budget --details --bytes --help"},
		{"sessions prune --budget 0 --", "--state-dir --json --caches --older-than --dry-run --delete --details --bytes --help"},
		{"sessions prune -scratch --b", "--bytes"},
		{"sessions prune --scratch --dry-run=false --d", "--details"},
		{"sessions prune --d", "--dry-run --delete --details"},
		{"sessions prune --usage-items --b", "--bytes"},
		{"sessions prune --effort", ""},
		{"sessions du --", "--state-dir --json --bytes --help"},
		{"sessions show --", "--state-dir --json --help"},
		{"sessions rm --", "--state-dir --json --force --dry-run --help"},
		{"prompts prune --", "--config --dry-run --help"},
		{"mcp add --env A=B --", "--workspace --config --env --approve --help"},
		{"mcp add --url https://example.com --", "--workspace --config --bearer-token-env-var --oauth-client-id --oauth-resource --approve --help"},
		{"mcp add demo -- echo --", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			assert.ElementsMatch(t, strings.Fields(tc.want), completionFlags(t, tc.args))
		})
	}
}

func TestCompletionKeepsEnvironmentOverrides(t *testing.T) {
	t.Parallel()
	res := uahWith(t, []string{"UAH_STATE_DIR=" + t.TempDir()}, "", "sessions", "prune", "--s", "--generate-shell-completion")
	require.Equal(t, 0, res.code, res.stderr)
	assert.Contains(t, res.stdout, "--state-dir:")
	assert.Contains(t, res.stdout, "--scratch:")
}

func TestCompletionSessionFlags(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ args, keep, omit string }{
		{"review --base= --c", "--commit", ""},
		{"exec --ask= --y", "--yolo", ""},
		{"exec --effort high --e", "--ephemeral", "--effort"},
		{"exec --m", "--model --max-disk --model-verbosity", ""},
		{"--yolo --", "--effort", "--yolo --ask --sandbox"},
		{"exec --ask never --", "--sandbox", "--yolo --ask"},
		{"run -m demo -q --json --goal --", "--effort --subagents", "--quiet --model --stream --stdin"},
		{"exec --last --", "--all", "--session --session-id --ephemeral"},
		{"exec --ephemeral --", "--session-id", "--session --last --all"},
		{"-s demo --", "--model", "--session --session-id"},
		{"resume --", "--last --all", "--session-id --session"},
		{"review --base main --", "--model --strict", "--base --uncommitted --commit --title --session"},
		{"review --title demo --", "--commit", "--uncommitted --base"},
	} {
		t.Run(tc.args, func(t *testing.T) {
			got := completionFlags(t, tc.args)
			assert.Subset(t, got, strings.Fields(tc.keep))
			for _, name := range strings.Fields(tc.omit) {
				assert.NotContains(t, got, name)
			}
		})
	}
}

func completionFlags(t *testing.T, args string) []string {
	t.Helper()
	res := uah(t, append(strings.Fields(args), "--generate-shell-completion")...)
	require.Equal(t, 0, res.code, res.stderr)
	var names []string
	for line := range strings.Lines(res.stdout) {
		name, usage, _ := strings.Cut(line, ":")
		require.NotEmpty(t, strings.TrimSpace(usage), "missing description for %q", name)
		names = append(names, name)
	}

	return names
}
