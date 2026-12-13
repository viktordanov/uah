package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/mod/semver"
)

const (
	project = "github.com/viktordanov/uah"
	repoURL = "https://" + project
)

type release struct {
	tag, previous string
	notes         string
	docs          map[string][]byte
}

func stable(tag string) bool {
	return tag != "" && semver.Canonical(tag) == tag && semver.Prerelease(tag) == ""
}

// git runs local object reads and a no-index diff. Disable lazy fetches,
// transports, replace refs, user configuration and interactive prompts.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "-c", "color.ui=false", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "HOME=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
	}
	if len(args) >= 2 && args[0] == "diff" && args[1] == "--no-index" {
		// The staging directory can be inside an unrelated checkout.
		// An explicit non-repository stops Git from finding its config.
		cmd.Env = append(cmd.Env, "GIT_DIR="+os.DevNull)
	}
	output, err := cmd.Output()
	if err != nil {
		return output, fmt.Errorf("git %s: %w", args[0], err)
	}

	return output, nil
}

func readRelease(ctx context.Context, dir, tag string) (release, error) {
	if !stable(tag) {
		return release{}, errors.New("invalid release tag")
	}
	ref, err := git(ctx, dir, "rev-parse", "--verify", "refs/tags/"+tag+"^{commit}")
	if err != nil {
		return release{}, fmt.Errorf("need existing local tag %s: %w", tag, err)
	}
	commit := strings.TrimSpace(string(ref))
	tags, err := git(ctx, dir, "for-each-ref", "--merged="+commit, "--format=%(refname:strip=2)", "refs/tags/v*")
	if err != nil {
		return release{}, err
	}
	prev := previousTag(tag, strings.Fields(string(tags)))
	if prev == "" {
		return release{}, fmt.Errorf("no earlier stable release tag in %s's local history", tag)
	}
	subjects, err := releaseSubjects(ctx, dir, "refs/tags/"+prev+".."+commit)
	if err != nil {
		return release{}, err
	}
	r := release{tag: tag, previous: prev, notes: releaseNotes(prev, tag, string(subjects)), docs: map[string][]byte{}}
	for _, name := range []string{"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md"} {
		data, err := git(ctx, dir, "cat-file", "blob", commit+":"+name)
		if err != nil || len(bytes.TrimSpace(data)) == 0 {
			return release{}, fmt.Errorf("missing or empty %s at %s", name, tag)
		}
		r.docs[name] = data
	}

	return r, nil
}

// Limit the draft to commits that touch the binary, its embedded
// assets or dependencies. A mixed commit still has a shipped path.
func releaseSubjects(ctx context.Context, dir, revisions string) ([]byte, error) {
	return git(ctx, dir, "log", "--encoding=UTF-8", "--no-merges", "--no-notes", "--reverse", "--format=%s", revisions,
		"--", ":(top)cmd/", ":(top)internal/", ":(top)go.mod", ":(top)go.sum",
		":(top,exclude,glob)**/*_test.go", ":(top,exclude,glob)**/testdata/**", ":(top,exclude,glob)**/README.md",
		":(top,exclude)internal/models/modelstest/", ":(top,exclude)internal/models/cmd/",
		":(top,exclude)internal/models/catalog-sources.json", ":(top,exclude)internal/instructions/default_prompt.diff",
		":(top,exclude,glob)**/LICENSE-codex", ":(top,exclude,glob)**/NOTICE-codex")
}

func previousTag(tag string, ancestors []string) string {
	var earlier string
	for _, v := range ancestors {
		if stable(v) && semver.Compare(v, tag) < 0 && semver.Compare(v, earlier) > 0 {
			earlier = v
		}
	}

	return earlier
}

var (
	conventional = regexp.MustCompile(`^([a-z]+)(?:\(([^)]+)\))?!?:\s+(.+)$`)
	markdown     = strings.NewReplacer("\\", "\\\\", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "`", "\\`", "<", "&lt;", ">", "&gt;")
)

// releaseNotes drafts grouped bullets for a maintainer to edit. Scope and
// commit IDs stay out of the copy. A commit subject cannot inject a heading.
func releaseNotes(prev, tag, subjects string) string {
	groups := map[string][]string{}
	seen := map[string]bool{}
	for line := range strings.SplitSeq(subjects, "\n") {
		title, subject := note(strings.TrimSpace(line))
		if title == "" || seen[subject] {
			continue
		}
		seen[subject] = true
		groups[title] = append(groups[title], subject)
	}
	var out strings.Builder
	for _, title := range []string{"New features", "Fixes", "Performance", "Other changes"} {
		if len(groups[title]) == 0 {
			continue
		}
		fmt.Fprintf(&out, "## %s\n\n", title)
		for _, text := range groups[title] {
			fmt.Fprintf(&out, "- **%s**\n", text)
		}
		out.WriteByte('\n')
	}
	fmt.Fprintf(&out, "**Full Changelog** [%s...%s](%s/compare/%s...%s)\n", prev, tag, repoURL, prev, tag)

	return out.String()
}

func note(subject string) (string, string) {
	group := "Other changes"
	if m := conventional.FindStringSubmatch(subject); m != nil {
		switch m[2] {
		case "ledger", "docs", "test", "tests":
			return "", ""
		}
		switch m[1] {
		case "feat":
			group = "New features"
		case "fix":
			group = "Fixes"
		case "perf":
			group = "Performance"
		case "chore", "test", "docs", "ci", "build", "wip", "style":
			return "", ""
		}
		subject = m[3]
	}
	if subject == "" {
		return "", ""
	}
	first, n := utf8.DecodeRuneInString(subject)
	subject = string(unicode.ToUpper(first)) + subject[n:]
	if !strings.ContainsAny(subject[len(subject)-1:], ".!?") {
		subject += "."
	}

	return group, markdown.Replace(subject)
}
