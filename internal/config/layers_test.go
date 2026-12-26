package config_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/hooks"
)

// layerHome isolates uah's home and UAH_EXTRA_CONFIG, and returns the
// user file and a workspace.
func layerHome(t *testing.T) (user, ws string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("UAH_HOME", filepath.Join(root, "home"))
	t.Setenv("UAH_EXTRA_CONFIG", "")

	return filepath.Join(root, "home", "config.toml"), filepath.Join(root, "ws")
}

func TestConfigLayers(t *testing.T) {
	t.Run("config.d in lexical order, then UAH_EXTRA_CONFIG, then the project file", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "model = \"user\"\neffort = \"low\"\n[approvals]\nallow = [\"u\"]\n[[hooks.Stop]]\ncommand = \"from-user\"\n")
		b := filepath.Join(config.LayerDir(), "20-b.toml")
		a := filepath.Join(config.LayerDir(), "10-a.toml")
		write(t, b, "model = \"b\"\n[approvals]\nallow = [\"b\"]\n[[hooks.Stop]]\ncommand = \"from-b\"\n")
		write(t, a, "model = \"a\"\neffort = \"medium\"\n[approvals]\nallow = [\"a\"]\n[[hooks.Stop]]\ncommand = \"from-a\"\n")
		write(t, filepath.Join(config.LayerDir(), "notes.txt"), "not a layer")
		extra := filepath.Join(t.TempDir(), "extra.toml")
		write(t, extra, "effort = \"high\"\n[approvals]\nallow = [\"x\"]\n[[hooks.Stop]]\ncommand = \"from-extra\"\n[projects.\""+ws+"\"]\ntrusted = true\n")
		write(t, config.ProjectFile(ws), "[approvals]\nallow = [\"p\"]\n[[hooks.Stop]]\ncommand = \"from-project\"\n")
		t.Setenv("UAH_EXTRA_CONFIG", extra)

		l, err := config.LoadLayers(user, ws)
		require.NoError(t, err)
		cfg := l.Merged()

		assert.Equal(t, "b", cfg.Model, "a later layer overrides an earlier one")
		assert.Equal(t, "high", cfg.Effort, "UAH_EXTRA_CONFIG merges after config.d")
		assert.Equal(t, []string{"u", "a", "b", "x", "p"}, cfg.Approvals.Allow, "lists add up in merge order")
		assert.True(t, l.Trusted, "a layer may trust a workspace")
		assert.Equal(t, []string{user, a, b, extra, config.ProjectFile(ws)}, l.Files())
		require.Len(t, l.Extra, 3)
		assert.Equal(t, []string{"config.d/10-a.toml", "config.d/20-b.toml", "UAH_EXTRA_CONFIG"}, []string{l.Extra[0].Name, l.Extra[1].Name, l.Extra[2].Name})

		list, err := cfg.HookList()
		require.NoError(t, err)
		var got [][2]string
		for _, h := range list {
			got = append(got, [2]string{h.Command, string(h.Source)})
		}
		assert.Equal(t, [][2]string{
			{"from-user", "user"}, {"from-a", "config.d/10-a.toml"}, {"from-b", "config.d/20-b.toml"},
			{"from-extra", "UAH_EXTRA_CONFIG"}, {"from-project", "project"},
		}, got)
	})

	t.Run("layer hooks run as written; project hooks need trust", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, filepath.Join(config.LayerDir(), "host.toml"), "[[hooks.Stop]]\ncommand = \"from-layer\"\n[projects.\""+ws+"\"]\ntrusted = true\n")
		write(t, config.ProjectFile(ws), "[[hooks.Stop]]\ncommand = \"from-project\"\n")
		cfg, _, err := config.Load(user, ws)
		require.NoError(t, err)
		list, err := cfg.HookList()
		require.NoError(t, err)
		trust, err := hooks.LoadTrust(filepath.Join(t.TempDir(), "trust.json"))
		require.NoError(t, err)
		runner, err := hooks.New(list, trust, ws)
		require.NoError(t, err)

		require.Len(t, list, 2)
		assert.True(t, runner.Trusted(list[0]), list[0].Command)
		assert.False(t, runner.Trusted(list[1]), list[1].Command)
	})

	t.Run("a later layer's [projects] entry replaces an earlier one", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[projects.\""+ws+"\"]\ntrusted = true\n")
		write(t, filepath.Join(config.LayerDir(), "a.toml"), "[projects.\""+ws+"\"]\ntrusted = false\n")
		write(t, config.ProjectFile(ws), "effort = \"max\"\n")

		cfg, files, err := config.Load(user, ws)

		require.NoError(t, err)
		assert.Empty(t, cfg.Effort, "the project file is not read")
		assert.Len(t, files, 2)
	})

	t.Run("relative paths in a layer are relative to it", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, filepath.Join(config.LayerDir(), "a.toml"), "model_instructions_file = \"system.md\"\n")

		cfg, _, err := config.Load(user, ws)

		require.NoError(t, err)
		assert.Equal(t, filepath.Join(config.LayerDir(), "system.md"), cfg.ModelInstructionsFile)
	})

	t.Run("errors", func(t *testing.T) {
		user, ws := layerHome(t)
		t.Setenv("UAH_EXTRA_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))
		_, _, err := config.Load(user, ws)
		require.ErrorContains(t, err, "UAH_EXTRA_CONFIG names")

		t.Setenv("UAH_EXTRA_CONFIG", "")
		write(t, filepath.Join(config.LayerDir(), "a.toml"), "efort = \"low\"\n")
		_, _, err = config.Load(user, ws)
		require.ErrorContains(t, err, `unknown key "efort"`)
	})
}

// TestConfigLayers_ToolPolicy: every file's [tools] allow narrows the
// others', whatever its place in the merge order, and the deny lists add
// up; a file without the key keeps the list, and an empty list allows none.
func TestConfigLayers_ToolPolicy(t *testing.T) {
	user, ws := layerHome(t)
	write(t, user, "[tools]\nallow = [\"Bash\", \"mcp__docs__*\", \"apply_patch\"]\ndeny = [\"mcp__docs__write\"]\n[projects.\""+ws+"\"]\ntrusted = true\n")
	write(t, filepath.Join(config.LayerDir(), "10-a.toml"), "[tools]\nallow = [\"Bash\", \"mcp__docs__read\", \"apply_patch\", \"ViewImage\"]\n")
	write(t, filepath.Join(config.LayerDir(), "20-b.toml"), "model = \"b\"\n")
	extra := filepath.Join(t.TempDir(), "extra.toml")
	write(t, extra, "[tools]\nallow = [\"Bash\", \"mcp__docs__read\", \"web_search\"]\ndeny = [\"Bash\"]\n")
	t.Setenv("UAH_EXTRA_CONFIG", extra)
	write(t, config.ProjectFile(ws), "[tools]\nallow = [\"Bash\", \"mcp__docs__*\", \"spawn_agent\"]\n")

	cfg, _, err := config.Load(user, ws)
	require.NoError(t, err)
	p := cfg.ToolPolicy()
	assert.Equal(t, []string{"Bash", "mcp__docs__read"}, p.Allow, "no file added a tool another left out")
	assert.Equal(t, []string{"mcp__docs__write", "Bash"}, p.Deny)

	write(t, config.ProjectFile(ws), "[tools]\nallow = []\n")
	cfg, _, err = config.Load(user, ws)
	require.NoError(t, err)
	assert.Equal(t, []string{}, cfg.ToolPolicy().Allow, "an empty list allows none")

	write(t, config.ProjectFile(ws), "[tools]\ndeny = [\"Edit\"]\n")
	_, _, err = config.Load(user, ws)
	require.Error(t, err)
	assert.Contains(t, err.Error(), config.ProjectFile(ws)+`: [tools]: unknown tool "Edit" (uah calls it apply_patch)`)

	t.Setenv("UAH_EXTRA_CONFIG", "")
	write(t, config.ProjectFile(ws), "")
	write(t, filepath.Join(config.LayerDir(), "10-a.toml"), "")
	write(t, user, "model = \"x\"\n")
	cfg, _, err = config.Load(user, ws)
	require.NoError(t, err)
	assert.False(t, cfg.ToolPolicy().Restricted(), "unset everywhere: every tool")
}

// TestConfigLayers_Advisor: a project file never sets the advisor's
// command, trusted or not, and a trusted one's is ignored with a notice;
// a file's backend replaces the files' before it, an empty command drops
// an earlier one, and a file that mixes the two backends' keys is an
// error.
func TestConfigLayers_Advisor(t *testing.T) {
	t.Run("an untrusted project's command is ignored", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[advisor]\nmodel = \"gpt-6.1-sol\"\n")
		write(t, config.ProjectFile(ws), "[advisor]\ncommand = [\"./advise.sh\"]\n")

		cfg, files, err := config.Load(user, ws)

		require.NoError(t, err)
		assert.Nil(t, cfg.Advisor.Command)
		assert.Equal(t, "gpt-6.1-sol", cfg.Advisor.Model)
		assert.Equal(t, []string{user}, files, "the project file is not read")
	})

	t.Run("a trusted project's command is ignored, with a notice", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[advisor]\nmodel = \"gpt-6.1-sol\"\neffort = \"xhigh\"\n[projects.\""+ws+"\"]\ntrusted = true\n")
		write(t, config.ProjectFile(ws), "[advisor]\ncommand = [\"./advise.sh\", \"--fast\"]\ninput = \"json\"\ntimeout = \"5m\"\n")

		l, err := config.LoadLayers(user, ws)

		require.NoError(t, err)
		assert.Equal(t, config.Advisor{Model: "gpt-6.1-sol", Effort: "xhigh", Timeout: "5m"}, l.Merged().Advisor, "the user's model stays; the project's other keys apply")
		require.Len(t, l.Notices, 1)
		assert.Contains(t, l.Notices[0], config.ProjectFile(ws)+": [advisor] command, input, and max_input_tokens are ignored")
	})

	t.Run("a trusted project's model beside an ignored key applies", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[advisor]\ncommand = [\"claude\", \"-p\"]\n[projects.\""+ws+"\"]\ntrusted = true\n")
		write(t, config.ProjectFile(ws), "[advisor]\nmodel = \"gpt-6.1-sol\"\nmax_input_tokens = 9000\n")

		l, err := config.LoadLayers(user, ws)

		require.NoError(t, err, "the ignored key does not mix the backends")
		assert.Equal(t, config.Advisor{Model: "gpt-6.1-sol"}, l.Merged().Advisor, "the project's model replaces the user's command")
		assert.Len(t, l.Notices, 1)
	})

	t.Run("a trusted project's empty command does not drop the user's", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[advisor]\ncommand = [\"claude\", \"-p\"]\n[projects.\""+ws+"\"]\ntrusted = true\n")
		write(t, config.ProjectFile(ws), "[advisor]\ncommand = []\n")

		l, err := config.LoadLayers(user, ws)

		require.NoError(t, err)
		assert.Equal(t, []string{"claude", "-p"}, l.Merged().Advisor.Command)
		assert.Len(t, l.Notices, 1)
	})

	t.Run("a later model replaces an earlier command", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[advisor]\ncommand = [\"claude\", \"-p\"]\ninput = \"json\"\nmax_input_tokens = 9000\n")
		write(t, filepath.Join(config.LayerDir(), "a.toml"), "[advisor]\nmodel = \"gpt-6.1-sol\"\n")

		cfg, _, err := config.Load(user, ws)

		require.NoError(t, err)
		assert.Equal(t, config.Advisor{Model: "gpt-6.1-sol"}, cfg.Advisor)
	})

	t.Run("an empty command drops an earlier command, not a model", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[advisor]\ncommand = [\"claude\", \"-p\"]\n")
		write(t, filepath.Join(config.LayerDir(), "a.toml"), "[advisor]\ncommand = []\n")

		cfg, _, err := config.Load(user, ws)

		require.NoError(t, err)
		assert.Empty(t, cfg.Advisor.Command)

		write(t, user, "[advisor]\nmodel = \"gpt-6.1-sol\"\neffort = \"high\"\n")
		cfg, _, err = config.Load(user, ws)
		require.NoError(t, err)
		assert.Equal(t, "gpt-6.1-sol", cfg.Advisor.Model)
		assert.Equal(t, "high", cfg.Advisor.Effort)
	})

	for name, table := range map[string]string{
		"model and command":      "model = \"m\"\ncommand = [\"claude\"]\n",
		"effort and command":     "effort = \"high\"\ncommand = [\"claude\"]\n",
		"model and input":        "model = \"m\"\ninput = \"json\"\n",
		"effort and token limit": "effort = \"high\"\nmax_input_tokens = 100\n",
	} {
		t.Run("a file with "+name, func(t *testing.T) {
			user, ws := layerHome(t)
			write(t, user, "[advisor]\n"+table)

			_, _, err := config.Load(user, ws)

			require.Error(t, err)
			assert.Contains(t, err.Error(), user+": [advisor]")
		})
	}
}

// TestConfigLayers_SubagentQuestions: [questions] subagents is off by
// default, the user file or a layer turns it on, and a trusted project's
// file can neither turn it on nor off: its key is ignored, with a notice.
func TestConfigLayers_SubagentQuestions(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		user, ws := layerHome(t)
		cfg, _, err := config.Load(user, ws)
		require.NoError(t, err)
		assert.False(t, cfg.SubagentQuestions())
	})

	t.Run("the user file turns it on", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, user, "[questions]\nsubagents = true\n")
		cfg, _, err := config.Load(user, ws)
		require.NoError(t, err)
		assert.True(t, cfg.SubagentQuestions())
	})

	t.Run("a layer turns it on", func(t *testing.T) {
		user, ws := layerHome(t)
		write(t, filepath.Join(config.LayerDir(), "questions.toml"), "[questions]\nsubagents = true\n")
		cfg, _, err := config.Load(user, ws)
		require.NoError(t, err)
		assert.True(t, cfg.SubagentQuestions())
	})

	for _, c := range []struct{ user, project string }{{"false", "true"}, {"true", "false"}} {
		t.Run("a trusted project's "+c.project+" is ignored, with a notice", func(t *testing.T) {
			user, ws := layerHome(t)
			write(t, user, "[questions]\nsubagents = "+c.user+"\n[projects.\""+ws+"\"]\ntrusted = true\n")
			write(t, config.ProjectFile(ws), "model = \"gpt-6.1-sol\"\n[questions]\nsubagents = "+c.project+"\n")

			l, err := config.LoadLayers(user, ws)

			require.NoError(t, err)
			assert.Equal(t, c.user == "true", l.Merged().SubagentQuestions(), "the user's choice stays")
			assert.Equal(t, "gpt-6.1-sol", l.Merged().Model, "the project's other keys apply")
			require.Len(t, l.Notices, 1)
			assert.Contains(t, l.Notices[0], config.ProjectFile(ws)+": [questions] subagents is ignored")
		})
	}
}

// TestLayersWithoutHalfWrittenFiles reads config.d while a layer in it is
// edited, as another uah does with uah mcp approve: the file the edit writes
// before it takes the layer's place is no layer.
func TestLayersWithoutHalfWrittenFiles(t *testing.T) {
	user, ws := layerHome(t)
	layer := filepath.Join(config.LayerDir(), "host.toml")
	write(t, layer, "model = \"m\"\n")
	done := make(chan error, 1)
	go func() {
		var err error
		for i := 0; i < 200 && err == nil; i++ {
			err = config.SetValue(layer, "auto_compact_percent", 1+i%99)
		}
		done <- err
	}()
	for {
		l, err := config.LoadLayers(user, ws)
		require.NoError(t, err)
		for _, file := range l.Files() { // none on btrfs at times: a listing can miss a file being replaced
			require.Equal(t, layer, file)
		}
		select {
		case err := <-done:
			require.NoError(t, err)

			return
		default:
		}
	}
}

// TestUpdateThroughCrossedLinks updates two files at once, each through a
// link in the other's folder: neither update waits for the other's lock
// while holding the one the other needs.
func TestUpdateThroughCrossedLinks(t *testing.T) {
	root := t.TempDir()
	in := func(name string) string { return filepath.Join(root, name) }
	for _, dir := range []string{"a", "m", "z/sub"} {
		require.NoError(t, os.MkdirAll(in(dir), 0o700))
	}
	require.NoError(t, os.Symlink(in("z/sub"), in("a/link")))
	for name, links := range map[string]map[string]string{
		"each in the other's folder": {in("m/one.toml"): in("z/one.toml"), in("z/two.toml"): in("m/two.toml")},
		"back out of a linked one":   {in("m/three.toml"): in("z/three.toml"), in("m/four.toml"): in("a/link") + "/../four.toml"},
	} {
		t.Run(name, func(t *testing.T) {
			for link, target := range links {
				require.NoError(t, os.Symlink(target, link))
			}
			for range 50 {
				done := make(chan error, len(links))
				for link, target := range links {
					require.NoError(t, os.WriteFile(target, []byte("model = \"m\"\n"), 0o600))
					go func() {
						_, err := config.AddNewSettings(link, "main", false)
						done <- err
					}()
				}
				require.NoError(t, errors.Join(<-done, <-done))
			}
		})
	}
}
