package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
	"mvdan.cc/sh/v3/syntax"
)

// Parse the PKGBUILD as Bash data. Never source the package definition.
// Offsets let the preview preserve comments, formatting and metadata.
type statement struct {
	start, end int
	text       string
}

type recipe map[string]statement

func parseRecipe(text string) (recipe, error) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(text), "PKGBUILD")
	if err != nil {
		return nil, err
	}
	entries := recipe{}
	for _, stmt := range file.Stmts {
		name := statementName(stmt)
		if name == "" || entries[name].text != "" {
			return nil, fmt.Errorf("unexpected statement or duplicate field at line %d", stmt.Pos().Line())
		}
		start, end := int(stmt.Pos().Offset()), int(stmt.End().Offset())
		entries[name] = statement{start: start, end: end, text: text[start:end]}
	}

	return entries, nil
}

func statementName(stmt *syntax.Stmt) string {
	if stmt.Background || stmt.Negated || len(stmt.Redirs) != 0 || stmt.Semicolon.IsValid() {
		return ""
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.FuncDecl:
		return cmd.Name.Value
	case *syntax.CallExpr:
		if len(cmd.Args) == 0 && len(cmd.Assigns) == 1 {
			a := cmd.Assigns[0]
			if a.Name != nil && !a.Append && a.Index == nil {
				return a.Name.Value
			}
		}
	}

	return ""
}

var (
	packageRelease = regexp.MustCompile(`^pkgrel=[1-9][0-9]*$`)
	packageSum     = regexp.MustCompile(`^sha256sums_(x86_64|aarch64)=\('[0-9a-f]{64}'\)$`)
	description    = regexp.MustCompile(`^pkgdesc='[^'\n]+'$`)
	literalList    = regexp.MustCompile(`^[a-z]+=\('[^'\n]+'(?:[[:space:]]+'[^'\n]+')*\)$`)
)

func archLinux(src, tag string, hashes checksums) (string, error) {
	fields, err := parseRecipe(src)
	if err != nil {
		return "", err
	}
	old := "v" + strings.TrimPrefix(fields["pkgver"].text, "pkgver=")
	if !stable(old) || semver.Compare(old, tag) > 0 || !packageRelease.MatchString(fields["pkgrel"].text) {
		return "", errors.New("expected an earlier or equal pkgver and a positive integer pkgrel")
	}
	if err := fields.check(); err != nil {
		return "", err
	}
	replacements := map[string]string{
		"pkgver":             "pkgver=" + tag[1:],
		"sha256sums_x86_64":  "sha256sums_x86_64=('" + hashes[linuxIntel] + "')",
		"sha256sums_aarch64": "sha256sums_aarch64=('" + hashes[linuxArm] + "')",
	}
	if old != tag {
		replacements["pkgrel"] = "pkgrel=1"
	}
	// Work backwards. An update from 1.9 to 1.10 changes byte offsets.
	for len(replacements) > 0 {
		var last string
		for k := range replacements {
			if last == "" || fields[k].start > fields[last].start {
				last = k
			}
		}
		f := fields[last]
		src = src[:f.start] + replacements[last] + src[f.end:]
		delete(replacements, last)
	}

	return src, nil
}

func (r recipe) check() error {
	required := map[string]string{
		"pkgname":  "pkgname=uah-bin",
		"arch":     "arch=('x86_64' 'aarch64')",
		"url":      "url='" + repoURL + "'",
		"license":  "license=('Apache-2.0')",
		"options":  "options=('!strip' '!debug')",
		"_archive": `_archive="uah-${pkgver}-${CARCH}-unknown-linux-gnu"`,
		"build":    buildChecks,
		"check":    versionChecks,
		"package":  installFiles,
	}
	for _, cpu := range []string{"x86_64", "aarch64"} {
		key := "source_" + cpu
		required[key] = key + `=("${url}/releases/download/v${pkgver}/uah-${pkgver}-` + cpu + `-unknown-linux-gnu.tar.gz")`
		if r["url"].start >= r[key].start || r["pkgver"].start >= r[key].start {
			return fmt.Errorf("url and pkgver must precede %s", key)
		}
		if !packageSum.MatchString(r["sha256sums_"+cpu].text) {
			return fmt.Errorf("expected a single SHA-256 for %s", cpu)
		}
	}
	for name, want := range required {
		if r[name].text != want {
			return fmt.Errorf("missing or unexpected %s definition", name)
		}
	}
	if r["pkgver"].start >= r["_archive"].start {
		return errors.New("pkgver must precede _archive")
	}

	return r.checkFields(required)
}

func (r recipe) checkFields(required map[string]string) error {
	for name, field := range r {
		switch name {
		case "pkgdesc":
			if !description.MatchString(field.text) {
				return errors.New("expected a literal pkgdesc")
			}
		case "provides":
			if field.text != `provides=("uah=${pkgver}")` || field.start < r["pkgver"].start {
				return errors.New("expected provides to use the declared pkgver")
			}
		case "depends", "optdepends", "conflicts":
			if !literalList.MatchString(field.text) {
				return fmt.Errorf("expected a literal list for %s", name)
			}
		case "pkgver", "pkgrel", "sha256sums_x86_64", "sha256sums_aarch64":
		default:
			if _, ok := required[name]; !ok {
				return fmt.Errorf("unexpected PKGBUILD field %q", name)
			}
		}
	}

	return nil
}

// Recipe excerpts from AUR uah-bin (SPDX-License-Identifier: 0BSD).
// These are the recipe's expected commands, compared as text. Completion
// files are made in build(), checked in check() and installed in package().
const buildChecks = `build() {
  cd "${_archive}"
  ./uah completion bash > uah.bash
  ./uah completion zsh > _uah
  ./uah completion fish > uah.fish
}`

const versionChecks = `check() {
  cd "${_archive}"
  [[ $(./uah --version) == "uah version v${pkgver}" ]]
  test -s uah.bash
  test -s _uah
  test -s uah.fish
}`

const installFiles = `package() {
  cd "${_archive}"
  install -Dm755 uah "${pkgdir}/usr/bin/uah"
  install -Dm644 LICENSE "${pkgdir}/usr/share/licenses/${pkgname}/LICENSE"
  install -Dm644 NOTICE "${pkgdir}/usr/share/licenses/${pkgname}/NOTICE"
  install -Dm644 THIRD_PARTY_NOTICES.md "${pkgdir}/usr/share/licenses/${pkgname}/THIRD_PARTY_NOTICES.md"
  install -Dm644 uah.bash "${pkgdir}/usr/share/bash-completion/completions/uah"
  install -Dm644 _uah "${pkgdir}/usr/share/zsh/site-functions/_uah"
  install -Dm644 uah.fish "${pkgdir}/usr/share/fish/vendor_completions.d/uah.fish"
}`
