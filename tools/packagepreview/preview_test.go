package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const oldFormula = `class Uah < Formula
  desc "Test package"
  homepage "https://github.com/viktordanov/uah"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/viktordanov/uah/releases/download/v1.9.9/uah-1.9.9-aarch64-apple-darwin.tar.gz"
      sha256 "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    end
    on_intel do
      url "https://github.com/viktordanov/uah/releases/download/v1.9.9/uah-1.9.9-x86_64-apple-darwin.tar.gz"
      sha256 "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/viktordanov/uah/releases/download/v1.9.9/uah-1.9.9-aarch64-unknown-linux-gnu.tar.gz"
      sha256 "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    end
    on_intel do
      url "https://github.com/viktordanov/uah/releases/download/v1.9.9/uah-1.9.9-x86_64-unknown-linux-gnu.tar.gz"
      sha256 "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
    end
  end

  def install
    bin.install "uah"
    generate_completions_from_executable(bin/"uah", "completion")
  end

  def caveats
    <<~EOS
      Keep this text.
    EOS
  end

  test do
    assert_match "uah version v#{version}", shell_output("#{bin}/uah --version")
  end
end
`

const oldArch = `# Recipe for tests
pkgname=uah-bin
pkgver=1.9.9
pkgrel=7
pkgdesc='Test package'
arch=('x86_64' 'aarch64')
url='https://github.com/viktordanov/uah'
license=('Apache-2.0')
depends=('bubblewrap')
provides=("uah=${pkgver}")
conflicts=('uah')
options=('!strip' '!debug')
_archive="uah-${pkgver}-${CARCH}-unknown-linux-gnu"
source_x86_64=("${url}/releases/download/v${pkgver}/uah-${pkgver}-x86_64-unknown-linux-gnu.tar.gz")
source_aarch64=("${url}/releases/download/v${pkgver}/uah-${pkgver}-aarch64-unknown-linux-gnu.tar.gz")
sha256sums_x86_64=('dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd')
sha256sums_aarch64=('cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc')

` + buildChecks + "\n\n" + versionChecks + "\n\n" + installFiles + "\n"

func fixture(t *testing.T) (options, checksums) {
	t.Helper()
	dir := t.TempDir()
	o := options{
		assets: filepath.Join(dir, "assets"), formula: filepath.Join(dir, "uah.rb"), pkgbuild: filepath.Join(dir, "PKGBUILD"),
		version: "1.10.0", output: filepath.Join(dir, "preview"),
	}
	require.NoError(t, os.Mkdir(o.assets, 0o700))
	require.NoError(t, os.WriteFile(o.formula, []byte(oldFormula), 0o600))
	require.NoError(t, os.WriteFile(o.pkgbuild, []byte(oldArch), 0o600))
	sums := checksums{}
	for _, p := range targets {
		name := "uah-1.10.0-" + p.triple + ".tar.gz"
		sums[p.triple] = writePair(t, o.assets, name, pack(t, members(t, p)))
	}
	return o, sums
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func TestPackagePreview_ExactlySixHashesAndDeterministicCopies(t *testing.T) {
	o, sums := fixture(t)
	r := testRelease()
	require.NoError(t, prepare(t.Context(), o, r))
	first := o.output
	o.output += "-second"
	require.NoError(t, prepare(t.Context(), o, r))
	for _, name := range []string{"notes.md", "uah.rb.diff", "Formula/uah.rb", "PKGBUILD"} {
		assert.Equal(t, read(t, filepath.Join(first, name)), read(t, filepath.Join(o.output, name)))
	}
	formula := read(t, filepath.Join(first, "Formula/uah.rb"))
	pkg := read(t, filepath.Join(first, "PKGBUILD"))
	diff := read(t, filepath.Join(first, "uah.rb.diff"))
	assert.Contains(t, diff, "diff --git a/Formula/uah.rb b/Formula/uah.rb\n")
	assert.Equal(t, 4, strings.Count(diff, "+      url "))
	assert.Equal(t, 4, strings.Count(diff, "+      sha256 "))
	want := strings.ReplaceAll(oldFormula, "1.9.9", "1.10.0")
	for ch, triple := range map[string]string{
		"a": "aarch64-apple-darwin", "b": "x86_64-apple-darwin",
		"c": "aarch64-unknown-linux-gnu", "d": "x86_64-unknown-linux-gnu",
	} {
		require.Len(t, sums[triple], 64)
		want = strings.ReplaceAll(want, strings.Repeat(ch, 64), sums[triple])
	}
	assert.Equal(t, want, formula)
	assert.Equal(t, strings.NewReplacer("pkgver=1.9.9", "pkgver=1.10.0", "pkgrel=7", "pkgrel=1",
		strings.Repeat("c", 64), sums["aarch64-unknown-linux-gnu"], strings.Repeat("d", 64), sums["x86_64-unknown-linux-gnu"]).Replace(oldArch), pkg)
	assert.Equal(t, oldArch, read(t, o.pkgbuild))
	assert.Equal(t, oldFormula, read(t, o.formula))
	assert.Equal(t, r.notes, read(t, filepath.Join(first, "notes.md")))

	notes := filepath.Join(o.output, "notes.md")
	require.NoError(t, os.WriteFile(notes, []byte("human edits\n"), 0o600))
	require.ErrorContains(t, prepare(t.Context(), o, r), "already exists")
	assert.Equal(t, "human edits\n", read(t, notes))
	stages, err := filepath.Glob(filepath.Join(filepath.Dir(first), ".uah-packagepreview-*"))
	require.NoError(t, err)
	assert.Empty(t, stages)

	o.output = filepath.Join(o.assets, "new")
	require.ErrorContains(t, prepare(t.Context(), o, r), "outside")
	assert.NoDirExists(t, o.output)
}

func TestPackagePreview_ResolvesDirectoryBeforeJoining(t *testing.T) {
	o, _ := fixture(t)
	other := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(other, "child"), 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(other, "assets"), 0o700))
	link := filepath.Join(filepath.Dir(o.assets), "link")
	require.NoError(t, os.Symlink(filepath.Join(other, "child"), link))

	// A lexical clean would read the valid fixture next to the link
	// instead of the empty assets directory reached through it.
	swapped := o
	swapped.assets = link + "/../assets"
	require.Error(t, prepare(t.Context(), swapped, testRelease()))
	assert.NoDirExists(t, o.output)

	o.output = link + "/../preview"
	require.NoError(t, prepare(t.Context(), o, testRelease()))
	assert.FileExists(t, filepath.Join(other, "preview/notes.md"))
	assert.NoDirExists(t, filepath.Clean(o.output))
	// The CLI must detect that the actual destination already exists
	// before it tries to read any tag from this empty repository.
	args := []string{"-version", "1.21.0", "-repo", other, "-assets", o.assets, "-formula", o.formula, "-pkgbuild", o.pkgbuild, "-out", o.output}
	require.ErrorContains(t, run(t.Context(), args, io.Discard, io.Discard), "already exists")
	assert.NoDirExists(t, filepath.Clean(o.output))
}

func TestPackagePreview_RejectsMissingSwappedOrUntrustedInputs(t *testing.T) {
	const arm = "uah-1.10.0-aarch64-apple-darwin.tar.gz"
	const intel = "uah-1.10.0-x86_64-apple-darwin.tar.gz"
	for _, tc := range []string{"missing archive", "missing hash", "incorrect hash", "wrong filename", "swapped bytes", "swapped with matching hash", "extra asset", "extra record", "symlink", "bad recipe", "bad formula"} {
		t.Run(tc, func(t *testing.T) {
			o, sums := fixture(t)
			path := filepath.Join(o.assets, arm)
			other := filepath.Join(o.assets, intel)
			write := func(path, text string) { require.NoError(t, os.WriteFile(path, []byte(text), 0o600)) }
			switch tc {
			case "missing archive":
				require.NoError(t, os.Remove(path))
			case "missing hash":
				require.NoError(t, os.Remove(path+".sha256"))
			case "incorrect hash":
				write(path+".sha256", sums[macIntel]+"  "+arm+"\n")
			case "wrong filename":
				write(path+".sha256", sums[macArm]+"  "+intel+"\n")
			case "swapped bytes":
				write(path, read(t, other))
			case "swapped with matching hash":
				writePair(t, o.assets, arm, []byte(read(t, other)))
			case "extra asset":
				write(other+".bak", "unexpected release file")
			case "extra record":
				write(path+".sha256", read(t, path+".sha256")+read(t, other+".sha256"))
			case "symlink":
				target := o.formula + ".copy"
				require.NoError(t, os.Rename(o.formula, target))
				require.NoError(t, os.Symlink(target, o.formula))
			case "bad recipe":
				write(o.pkgbuild, oldArch+"\npkgrel=3\n")
			case "bad formula":
				write(o.formula, strings.Replace(oldFormula, macArm, macIntel, 1))
			}
			require.Error(t, prepare(t.Context(), o, testRelease()))
			assert.NoDirExists(t, o.output)
		})
	}
}

func TestPackagePreview_ChecksRecipesAndPreservesPkgrelForSameVersion(t *testing.T) {
	tag := testRelease().previous
	sums := checksums{macArm: strings.Repeat("a", 64), macIntel: strings.Repeat("b", 64), linuxArm: strings.Repeat("c", 64), linuxIntel: strings.Repeat("d", 64)}
	formula, err := homebrew(oldFormula, tag, sums)
	require.NoError(t, err)
	assert.Equal(t, oldFormula, formula)
	pkg, err := archLinux(oldArch, tag, sums)
	require.NoError(t, err)
	assert.Equal(t, oldArch, pkg)
	for _, mod := range [][2]string{
		{"on_arm", "on_intel"},
		{macArm, macIntel},
		{"1.9.9", "1.8.8"},
		{"sha256", "sha1"},
		{"viktordanov/uah", "other/repository"},
		{"generate_completions_from_executable", "another_step"},
		{"uah --version", "uah --help"},
		{"Keep this text.", "#{command}"},
		{"class Uah", "class Another"},
	} {
		src := strings.Replace(oldFormula, mod[0], mod[1], 1)
		_, err := homebrew(src, tag, sums)
		assert.Error(t, err, "%q", mod)
	}
	for _, mod := range [][2]string{
		{"pkgname=uah-bin", "pkgname=uah-bin\npkgver=1.9.9"},
		{"pkgrel=7", "pkgrel=0"},
		{"'!strip' '!debug'", "'!strip' '!debug' '!check'"},
		{"options=('!strip' '!debug')", "# removed options"},
		{"pkgver=1.9.9", "pkgver=1.9.9\ntrue"},
		{"'Test package'", `"$(command)"`},
		{"source_x86_64", "source_aarch64"},
		{linuxIntel, linuxArm},
		{"'bubblewrap'", "<(command)"},
		{"pkgdesc='Test package'", "pkgdesc() { command; }"},
		{"sha256sums_aarch64", "sha256sums_other"},
		{"./uah completion fish", "./uah completion bash"},
		{"test -s _uah", "true"},
		{"./uah --version", "./uah --help"},
		{"NOTICE ", "LICENSE "},
		{"completions/uah", "completions/other"},
	} {
		src := strings.Replace(oldArch, mod[0], mod[1], 1)
		_, err := archLinux(src, tag, sums)
		assert.Error(t, err, "%q", mod)
	}
	const urlField = "url='https://github.com/viktordanov/uah'\n"
	_, err = archLinux(strings.Replace(oldArch, urlField, "", 1)+urlField, tag, sums)
	require.ErrorContains(t, err, "precede")

	_, err = homebrew(oldFormula, "v1.9.8", sums)
	require.Error(t, err)
	_, err = archLinux(oldArch, "v1.9.8", sums)
	require.Error(t, err)
}

func TestPackagePreview_GroupedReleaseNotes(t *testing.T) {
	prev := previousTag("v1.10.1", []string{"v1.9.9", "v1.10.0", "v1.10.1-rc.2", "v1.10.2", "v1.10.1", "v1.10", "other"})
	require.Equal(t, "v1.10.0", prev)
	assert.Empty(t, previousTag("v1.0.0", []string{"v1.0.0", "v1.1.0"}))
	const subjects = `fix(tui): close [tab]
feat(engine)!: show results
fix(tui): close [tab]
chore(ci): skip this
fix(ledger): close item
fix(tests): isolate host dependencies and validate fixtures
fix(test): restore the harness
docs: examples
test(agents): add coverage
perf: use less memory!
**Highlight** <code>`
	want := `## New features

- **Show results.**

## Fixes

- **Close \[tab\].**

## Performance

- **Use less memory!**

## Other changes

- **\*\*Highlight\*\* &lt;code&gt;.**

**Full Changelog** [v1.10.0...v1.10.1](https://github.com/viktordanov/uah/compare/v1.10.0...v1.10.1)
`
	assert.Equal(t, want, releaseNotes(prev, "v1.10.1", subjects))
}

func TestPackagePreview_OnlyStableLocalTagAndNewDestination(t *testing.T) {
	var help bytes.Buffer
	require.NoError(t, run(t.Context(), []string{"-help"}, io.Discard, &help))
	assert.Contains(t, help.String(), "-assets")
	for _, v := range []string{"", "v1.2.3", "1.2", "1.2.3-rc.1", "1.02.3", "1.2.3+custom", "1.2.3^", "../other", "--all"} {
		err := run(t.Context(), []string{"-version", v, "-assets", "a", "-formula", "f", "-pkgbuild", "p", "-out", "x"}, io.Discard, io.Discard)
		assert.ErrorContains(t, err, "expected -version", fmt.Sprintf("invalid: %q", v))
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(filepath.Join(dir, "missing"), path))
	assert.ErrorContains(t, newDestination(path), "already exists")
	assert.ErrorContains(t, newDestination(dir), "already exists")
}
