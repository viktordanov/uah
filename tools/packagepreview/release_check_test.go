package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type candidateRepo struct {
	*testing.T
	dir string
}

func (r candidateRepo) git(args ...string) string {
	r.Helper()
	out, err := git(r.Context(), r.dir, args...)
	require.NoError(r.T, err, args)
	return strings.TrimSpace(string(out))
}

func (r candidateRepo) write(name, content string) {
	r.Helper()
	file := filepath.Join(r.dir, name)
	require.NoError(r.T, os.MkdirAll(filepath.Dir(file), 0o700))
	require.NoError(r.T, os.WriteFile(file, []byte(content), 0o600))
}

func (r candidateRepo) commit() {
	r.Helper()
	r.git("add", "--all")
	r.git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
}

// Compare the preflight with packagepreview using just a local Git history.
func TestReleaseCheck(t *testing.T) {
	const (
		draft  = "docs/ledger/RELEASE-1.10.md"
		mod    = "module example.com/fixture\n"
		marker = "<!-- release-notes -->\n"
	)
	base := candidateRepo{t, t.TempDir()}
	base.git("init", "-q", "-b", "main")
	base.write("go.mod", mod)
	base.write("scripts/release-check.sh", read(t, "../../scripts/release-check.sh"))
	base.write("docs/assets/title.html", "(v1.10.0)")
	base.commit()
	base.git("update-ref", "refs/remotes/origin/main", "HEAD")
	tags := []string{"v1.9.9", "v1.9.10-rc1", "v1.8.11"}
	for _, tag := range tags {
		base.git("tag", tag)
	}
	base.git("checkout", "-qb", "candidate")
	public := releaseNotes(previousTag("v1.10.0", tags), "v1.10.0", "fix: fixed a bug")
	for _, tc := range []struct{ name, problem string }{
		{"ready", ""}, {"report only", ""}, {"patch", ""}, {"agentbench", ""},
		{"version", "MAJOR.MINOR.PATCH"}, {"older", "must follow"}, {"taken", "already exists"},
		{"dirty", "clean"}, {"behind", "origin/main"}, {"replace", "replace"}, {"title", "title.html"},
		{"missing marker", "release-notes"}, {"duplicate marker", "release-notes"},
		{"wrong base", "v1.9.9...v1.10.0"}, {"private footer", "Full Changelog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := candidateRepo{t, filepath.Join(t.TempDir(), "release candidate")}
			require.NoError(t, os.CopyFS(repo.dir, os.DirFS(base.dir)))
			version, want := "1.10.0", public
			text := "- [ ] Keep this internal\n\n" + marker + "\n" + public
			switch tc.name {
			case "version":
				version = "v1.10.0"
			case "older":
				version = "1.8.1"
			case "taken":
				repo.git("tag", "v1.10.0")
			case "replace":
				repo.write("go.mod", mod+"replace (\n example.com/core => ../local\n)\n")
			case "title":
				repo.write("docs/assets/title.html", "(v1.9.0)")
			case "patch":
				version = "1.10.1"
				repo.git("tag", "v1.10.0")
				want = releaseNotes("v1.10.0", "v1.10.1", "fix: patched")
				text = marker + want
			case "agentbench":
				repo.write("tools/agentbench/README.md", "updated")
			case "missing marker":
				text = public
			case "duplicate marker":
				text = marker + text
			case "wrong base":
				text = strings.ReplaceAll(text, "v1.9.9", "v1.8.11")
			case "private footer":
				text += "internal notes\n"
			}
			repo.write(draft, text)
			repo.commit()
			if tc.name == "dirty" {
				repo.write("extra", "local work")
			}
			if tc.name == "behind" {
				repo.git("update-ref", "refs/remotes/origin/main", "HEAD")
				repo.git("checkout", "-q", "main")
			}
			before := repo.git("show-ref")
			var report bytes.Buffer
			cmd := exec.CommandContext(t.Context(), "bash", "scripts/release-check.sh", version)
			if tc.name == "report only" {
				want = ""
			} else {
				cmd.Args = append(cmd.Args, "--notes")
			}
			cmd.Dir, cmd.Stderr = repo.dir, &report
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1"}
			out, err := cmd.Output()
			require.Equal(t, before, repo.git("show-ref"))
			if tc.problem != "" {
				require.Error(t, err)
				require.Contains(t, report.String(), tc.problem)
				require.Empty(t, out)
				return
			}
			require.NoError(t, err, report.String())
			require.Equal(t, want, string(out))
			require.Contains(t, report.String(), repo.git("rev-parse", "HEAD"))
			require.Equal(t, tc.name == "agentbench", strings.Contains(report.String(), "agentbench tasks"))
			require.Empty(t, repo.git("status", "--porcelain"))
		})
	}
}
