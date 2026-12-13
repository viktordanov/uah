package contextprep_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/viktordanov/uah/internal/contextprep"
)

func TestSandboxNotesName(t *testing.T) {
	t.Parallel()
	var a contextprep.Adapter = contextprep.SandboxNotes{}
	assert.Equal(t, "sandbox", a.Name())
}

const sandboxTemp = "/state/sessions/operations/s1/tmp"

func TestSandboxNotesPrepare(t *testing.T) {
	t.Parallel()
	scratch := "$TMPDIR (" + sandboxTemp + ") is this session's private scratch directory, writable in every mode: " +
		"use it for temporary files. To opt in to a disposable Go build cache, write GOCACHE=\"$UAH_GO_CACHE\" directly in the Bash command."
	ps := "ps and pgrep fail in the sandbox (lsof works); request escalation to list processes."
	sockets := "Local sockets count as network: docker and other clients of a daemon's socket fail in the sandbox, " +
		"so request escalation for them from the first try."
	for _, tc := range []struct {
		name string
		f    contextprep.Facts
		want string
	}{
		{
			name: "no sandbox",
			f:    contextprep.Facts{GOOS: "darwin", Sandbox: contextprep.Sandbox{TempDir: sandboxTemp}},
		},
		{
			name: "read-only on macOS",
			f:    contextprep.Facts{GOOS: "darwin", Shell: "/bin/zsh", Sandbox: contextprep.Sandbox{Mode: "read-only", TempDir: sandboxTemp}},
			want: "Sandbox: read-only. Commands can read any file and write only $TMPDIR.\n" + scratch + "\n" + ps + "\n" + sockets,
		},
		{
			name: "workspace-write with network on macOS",
			f: contextprep.Facts{GOOS: "darwin", Shell: "/bin/zsh", Sandbox: contextprep.Sandbox{
				Mode: "workspace-write", Network: true, TempDir: sandboxTemp,
			}},
			want: "Sandbox: workspace-write. Commands can read any file and write the workspace, /tmp, and $TMPDIR; " +
				".git, .uah, .agents, and .codex stay read-only.\n" + scratch + "\n" + ps,
		},
		{
			name: "workspace-write on Linux",
			f:    contextprep.Facts{GOOS: "linux", Shell: "/bin/bash", Sandbox: contextprep.Sandbox{Mode: "workspace-write", TempDir: sandboxTemp, WritableRoots: []string{"/extra", "/with spaces"}}},
			want: "Sandbox: workspace-write. Commands can read any file and write the workspace, /tmp, and $TMPDIR; " +
				".git, .uah, .agents, and .codex stay read-only.\n" + scratch + "\nAdditional writable roots: [\"/extra\" \"/with spaces\"].",
		},
		{
			// A sandboxed session always has one; without, the $TMPDIR line has no value.
			name: "read-only without a temp dir",
			f:    contextprep.Facts{GOOS: "linux", Sandbox: contextprep.Sandbox{Mode: "read-only", WritableRoots: []string{"/extra"}}},
			want: "Sandbox: read-only. Commands can read any file and write only $TMPDIR.",
		},
		{
			name: "read-only with macOS's bash",
			f:    contextprep.Facts{GOOS: "darwin", Shell: "/bin/bash", Sandbox: contextprep.Sandbox{Mode: "read-only", Network: true, TempDir: sandboxTemp}},
			want: "Sandbox: read-only. Commands can read any file and write only $TMPDIR.\n" + scratch + "\n" +
				"macOS's /bin/bash ignores $TMPDIR for heredoc files, so heredocs fail here; " +
				"write the text with printf to a file in $TMPDIR instead.\n" + ps,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, contextprep.SandboxNotes{}.Prepare(context.Background(), tc.f))
			assert.Equal(t, tc.want, contextprep.SandboxNotes{}.Correction(t.Context(), tc.f))
		})
	}
}

func TestSandboxNotesCorrectionWithOverrides(t *testing.T) {
	t.Parallel()
	user := t.TempDir()
	write(t, filepath.Join(user, "context", "sandbox", "tmpdir.md"), string(module("id: tmpdir\ndescription: custom cache\n", "Private files in {{tmpdir}}.")))
	write(t, filepath.Join(user, "context", "sandbox", "processes.md"), string(module("id: processes\ndescription: hidden process listing\nenabled: false\n", "Private process note.")))
	ms := contextprep.Load(contextprep.Sources{UserDir: user})
	notes := contextprep.SandboxNotes{Modules: ms}
	facts := contextprep.Facts{GOOS: "darwin", Sandbox: contextprep.Sandbox{Mode: "read-only", TempDir: sandboxTemp}}
	text := notes.Correction(t.Context(), facts)
	assert.Contains(t, text, "Private files in "+sandboxTemp)
	assert.NotContains(t, text, "pgrep")
	assert.NotContains(t, text, "Private process note.")
	assert.Equal(t, notes.Prepare(t.Context(), facts), text)
}

func TestSandboxNotesBoundWritableRoots(t *testing.T) {
	t.Parallel()
	f := contextprep.Facts{Sandbox: contextprep.Sandbox{Mode: "workspace-write", WritableRoots: []string{"/short", "/" + strings.Repeat("重", contextprep.MaxAdapterBytes), "/must-not-fit"}}}
	notes := contextprep.SandboxNotes{}
	for _, text := range []string{notes.Correction(t.Context(), f), contextprep.Prepare(t.Context(), f, notes)} {
		assert.True(t, utf8.ValidString(text))
		assert.Contains(t, text, "workspace-write")
		assert.Contains(t, text, "writable roots omitted")
		assert.NotContains(t, text, "/must-not-fit")
		assert.NotContains(t, text, "重", "never display half a root")
	}
	assert.LessOrEqual(t, len(notes.Correction(t.Context(), f)), contextprep.MaxAdapterBytes)
	f.Sandbox.WritableRoots = []string{"/one", "/two"}
	assert.Contains(t, notes.Correction(t.Context(), f), "Additional writable roots: [\"/one\" \"/two\"].")
}
