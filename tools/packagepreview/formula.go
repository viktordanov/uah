package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

// Match the maintained tap's release slots only. Verifying the original
// platform blocks catches a valid URL in the wrong OS or CPU branch.
var formulaPair = regexp.MustCompile(`(?m)^      url "https://github\.com/viktordanov/uah/releases/download/([^/"\n]+)/([^/"\n]+)"\n      sha256 "([0-9a-f]{64})"$`)

func homebrew(src, tag string, hashes checksums) (string, error) {
	pairs := formulaPair.FindAllStringSubmatch(src, -1)
	if len(pairs) != len(targets) {
		return "", errors.New("expected four adjacent release URL and SHA-256 pairs")
	}
	old := pairs[0][1]
	if !stable(old) || semver.Compare(old, tag) > 0 {
		return "", fmt.Errorf("unexpected template version %q", old)
	}
	current := checksums{}
	for _, pair := range pairs {
		for _, p := range targets {
			if pair[1] == old && pair[2] == assetName(old, p.triple) {
				current[p.triple] = pair[3]
			}
		}
	}
	before, after, ok := strings.Cut(src, formulaBlocks(old, current))
	if !ok || len(current) != len(targets) {
		return "", errors.New("archive names do not match the platform branches")
	}
	if !formulaHeader.MatchString(before) || !formulaFooter(after) {
		return "", errors.New("unrecognized formula layout, install, completions or version check")
	}

	return before + formulaBlocks(tag, hashes) + after, nil
}

func formulaBlocks(tag string, sums checksums) string {
	var b strings.Builder
	write := func(cpu, triple string) {
		fmt.Fprintf(&b, "    on_%s do\n      url \"%s/releases/download/%s/%s\"\n      sha256 \"%s\"\n    end\n",
			cpu, repoURL, tag, assetName(tag, triple), sums[triple])
	}
	b.WriteString("  on_macos do\n")
	write("arm", macArm)
	write("intel", macIntel)
	b.WriteString("  end\n\n  on_linux do\n")
	write("arm", linuxArm)
	write("intel", linuxIntel)
	b.WriteString("  end\n")

	return b.String()
}

var formulaHeader = regexp.MustCompile(`\A(?:#[^\n]*\n)*class Uah < Formula
  desc "[^"#\\\r\n]+"
  homepage "https://github\.com/viktordanov/uah"
  license "Apache-2\.0"

\z`)

func formulaFooter(src string) bool {
	const install = `
  def install
    bin.install "uah"
    generate_completions_from_executable(bin/"uah", "completion")
  end

`
	const check = `  test do
    assert_match "uah version v#{version}", shell_output("#{bin}/uah --version")
  end
end
`
	body, ok := strings.CutPrefix(src, install)
	if !ok {
		return false
	}
	body, ok = strings.CutSuffix(body, check)
	if !ok || body == "" {
		return ok
	}
	// Keep the tap's optional prose verbatim, but reject other code.
	body, start := strings.CutPrefix(body, "  def caveats\n    <<~EOS\n")
	body, end := strings.CutSuffix(body, "    EOS\n  end\n\n")
	if !start || !end || strings.Contains(body, "#{") {
		return false
	}
	for line := range strings.SplitSeq(body, "\n") {
		if strings.TrimSpace(line) == "EOS" {
			return false
		}
	}

	return true
}
