package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

//go:embed manifest.json
var defaultManifest []byte

const (
	licenseFile = "LICENSE"
	sourceURL   = "https://github.com/openai/codex"
	maxBytes    = 4 << 20
)

type manifest struct {
	Version   int     `json:"version"`
	Source    string  `json:"source"`
	License   string  `json:"license"`
	Base      release `json:"base"`
	Candidate release `json:"candidate"`
	Files     []pin   `json:"files"`
	Assets    []asset `json:"assets"`
}

type release struct {
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
}

type pin struct {
	Path      string `json:"path"`
	Base      string `json:"base_sha256"`
	Candidate string `json:"candidate_sha256"`
}

type asset struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Path       string `json:"path"`
	Local      string `json:"local"`
	LocalSHA   string `json:"local_sha256"`
	Reference  string `json:"reference"`
	Adaptation string `json:"adaptation"`
	// A prompt selector names the model. A tool selector is the exact
	// declaration line. Rust source comparisons never execute the source.
	Selector     string   `json:"selector"`
	UpstreamName string   `json:"upstream_name"`
	LocalName    string   `json:"local_name"`
	LocalSymbol  string   `json:"local_symbol"`
	Registration string   `json:"registration"`
	Receiver     string   `json:"receiver,omitempty"`
	Constructor  string   `json:"constructor,omitempty"`
	WireTest     string   `json:"wire_test"`
	Watch        []string `json:"watch"`
	Keep         []string `json:"keep"`
	Omit         []string `json:"omit"`
	Fields       []string `json:"fields"`
}

var (
	stable     = regexp.MustCompile(`^rust-v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	commitID   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	identifier = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
)

func digest(b []byte) string {
	h := sha256.Sum256(b)

	return hex.EncodeToString(h[:])
}

func parseManifest(data []byte) (manifest, error) {
	var m manifest
	if err := json.Unmarshal(data, &m, json.RejectUnknownMembers(true)); err != nil {
		return m, fmt.Errorf("invalid manifest: %w", err)
	}
	if m.Version != 1 || m.Source != sourceURL || m.License != "Apache-2.0" {
		return m, errors.New("expected version 1, openai/codex and Apache-2.0")
	}
	if m.Base.Tag == m.Candidate.Tag || m.Base.Commit == m.Candidate.Commit {
		return m, errors.New("the review needs two distinct releases")
	}
	for _, r := range []release{m.Base, m.Candidate} {
		if !stable.MatchString(r.Tag) || !commitID.MatchString(r.Commit) {
			return m, fmt.Errorf("expected a stable rust-vX.Y.Z tag and full commit for %q", r.Tag)
		}
	}

	return m, m.validateAssets()
}

func (m manifest) validateAssets() error {
	files := map[string]bool{}
	for _, p := range m.Files {
		if files[p.Path] || (p.Path != licenseFile && p.Path != "NOTICE" && !strings.HasPrefix(p.Path, "codex-rs/")) {
			return fmt.Errorf("duplicate or invalid source path %q", p.Path)
		}
		files[p.Path] = true
	}
	if !files[licenseFile] || !files["NOTICE"] || len(m.Assets) == 0 {
		return errors.New("pin LICENSE, NOTICE and at least one asset")
	}
	ids := map[string]bool{}
	for _, a := range m.Assets {
		if !identifier.MatchString(a.ID) || ids[a.ID] || !files[a.Path] || !strings.HasPrefix(a.Path, "codex-rs/") || !strings.HasPrefix(a.Local, "internal/") || strings.TrimSpace(a.Adaptation) == "" {
			return fmt.Errorf("missing provenance or duplicate asset %q", a.ID)
		}
		if err := a.validate(); err != nil {
			return fmt.Errorf("%s: %w", a.ID, err)
		}
		ids[a.ID] = true
	}

	return nil
}

func (a asset) validate() error {
	switch a.Kind {
	case "prompt":
		if !identifier.MatchString(a.Selector) || a.Reference == "" || a.LocalSHA == "" {
			return errors.New("prompt needs a model selector, local digest and verbatim reference")
		}
	case "rubric", "grammar":
		if a.LocalSHA == "" {
			return errors.New("missing local digest")
		}
	case "tool":
		return a.validateTool()
	case "catalog":
		return checkFields(a.Fields)
	default:
		return fmt.Errorf("unknown asset kind %q", a.Kind)
	}

	return nil
}

func (a asset) validateTool() error {
	file, name, ok := strings.Cut(a.LocalSymbol, "#")
	if !ok || !token.IsIdentifier(name) || !internalGo(a.Registration) || (a.LocalSymbol != coreBash && !internalGo(file)) {
		return errors.New("tool needs a local constant and its registration file")
	}
	if a.LocalSymbol == coreBash {
		if a.Receiver != "" || a.Constructor != "" {
			return errors.New("builtin registration must be a standalone function")
		}
	} else if !token.IsIdentifier(a.Receiver) || a.Receiver == "_" {
		return errors.New("tool needs a registry receiver type")
	} else if !token.IsIdentifier(a.Constructor) || a.Constructor == "_" {
		return errors.New("tool needs a registry constructor")
	}
	if !identifier.MatchString(a.UpstreamName) || !identifier.MatchString(a.LocalName) || !strings.Contains(a.Selector, `"`+a.UpstreamName+`"`) || a.WireTest == "" {
		return errors.New("tool needs a declaration, upstream and local names and a wire test")
	}

	return nil
}

func internalGo(file string) bool {
	return strings.HasPrefix(file, "internal/") && strings.HasSuffix(file, ".go") && !strings.HasSuffix(file, "_test.go") && fs.ValidPath(file)
}

// readFile confines every lookup to its declared tree, even if a path is
// replaced during the run. Refuse links, devices and oversized inputs.
func readFile(root *os.Root, name string) ([]byte, error) {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") || name == "." {
		return nil, fmt.Errorf("invalid relative path %q", name)
	}
	var leaf os.FileInfo
	for p := name; p != "."; p = path.Dir(p) {
		info, err := root.Lstat(p)
		if err != nil {
			return nil, fmt.Errorf("inspect %s: %w", p, err)
		}
		if p == name {
			leaf = info
		}
		if info.Mode()&os.ModeSymlink != 0 || p == name && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("refusing symlink or special file %q", p)
		}
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", name, err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, leaf) {
		return nil, fmt.Errorf("input %q changed while opening", name)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if len(data) > maxBytes || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, fmt.Errorf("expected UTF-8 text up to %d bytes in %s", maxBytes, name)
	}

	return data, nil
}

type snapshot map[string][]byte

// refs.txt is the original output of git ls-remote. Annotated release
// tags must resolve to their peeled commit, not the tag object's ID.
func verifyRef(refs []byte, r release) error {
	want := "refs/tags/" + r.Tag + "^{}"
	seen := false
	for line := range strings.SplitSeq(string(refs), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != want {
			continue
		}
		if seen || fields[0] != r.Commit {
			return fmt.Errorf("ambiguous or mismatched peeled tag %s", r.Tag)
		}
		seen = true
	}
	if !seen {
		return fmt.Errorf("missing peeled tag %s in refs.txt", r.Tag)
	}

	return nil
}

func (m manifest) load(root *os.Root, r release) (snapshot, error) {
	refs, err := readFile(root, "refs.txt")
	if err != nil {
		return nil, err
	}
	if err := verifyRef(refs, r); err != nil {
		return nil, err
	}
	files := snapshot{}
	for _, p := range m.Files {
		data, err := readFile(root, r.Commit+"/"+p.Path)
		if err != nil {
			return nil, err
		}
		want := p.Base
		if r == m.Candidate {
			want = p.Candidate
		}
		if got := digest(data); got != want {
			return nil, fmt.Errorf("%s %s SHA-256 mismatch: got %s, expected %s", r.Tag, p.Path, got, want)
		}
		files[p.Path] = data
	}

	return files, nil
}

func checkLicense(root *os.Root, base, candidate snapshot) error {
	for _, name := range []string{licenseFile, "NOTICE"} {
		local, err := readFile(root, "internal/sandbox/seatbelt/"+name+"-codex")
		if err != nil {
			return err
		}
		if name == licenseFile && digest(local) != "d17f227e4df5da1600391338865ce0f3055211760a36688f816941d58232d8dc" {
			return errors.New("unrecognized Codex Apache-2.0 license")
		}
		if len(local) == 0 || !bytes.Equal(local, base[name]) || !bytes.Equal(local, candidate[name]) {
			return fmt.Errorf("upstream %s changed or differs from local attribution", name)
		}
	}
	notices, err := readFile(root, "THIRD_PARTY_NOTICES.md")
	if err != nil {
		return err
	}
	credit := codexCredit(notices)
	for _, part := range []string{"<" + sourceURL + ">", "Copyright 2025 OpenAI", "Licensed under the Apache License, Version 2.0"} {
		if !strings.Contains(credit, part) {
			return fmt.Errorf("missing Codex attribution %q", part)
		}
	}

	return nil
}

// Only attribution in the OpenAI Codex section counts. Other projects,
// fenced examples and Markdown comments can repeat the same text.
func codexCredit(data []byte) string {
	doc := goldmark.DefaultParser().Parse(text.NewReader(data))
	var credit strings.Builder
	active, found := false, false
	for node := doc.FirstChild(); node != nil; node = node.NextSibling() {
		if h, ok := node.(*ast.Heading); ok && h.Level <= 2 {
			active = h.Level == 2 && string(bytes.TrimSpace(h.Lines().Value(data))) == "OpenAI Codex"
			if active && found {
				return "" // ambiguous attribution
			}
			found = found || active
		}
		if !active || node.Kind() != ast.KindParagraph {
			continue
		}
		noticeText(&credit, node, data)
		credit.WriteByte(' ')
	}

	return strings.Join(strings.Fields(credit.String()), " ")
}

func noticeText(out *strings.Builder, parent ast.Node, data []byte) {
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		switch v := n.(type) {
		case *ast.Text:
			out.Write(v.Segment.Value(data))
			if v.SoftLineBreak() || v.HardLineBreak() {
				out.WriteByte(' ')
			}
		case *ast.Emphasis:
			noticeText(out, v, data)
		case *ast.AutoLink:
			fmt.Fprintf(out, " <%s> ", v.URL(data))
		case *ast.Link:
			noticeText(out, v, data)
			if string(v.Destination) == sourceURL {
				fmt.Fprintf(out, " <%s> ", v.Destination)
			}
		default:
			out.WriteByte(' ')
		}
	}
}
