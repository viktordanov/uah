// Command modelgen previews and writes a model update from two local files.
// No network or provider credentials are involved.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/models"
)

const (
	policyPath   = "internal/models/catalog-sources.json"
	bundlePath   = "internal/models/bundled.json"
	fixturePath  = "internal/models/testdata/catalog.json"
	defaultsPath = "internal/app/catalog_defaults.go"
)

type policy struct {
	Tag          string   `json:"tag"`
	Commit       string   `json:"commit"`
	StableHash   string   `json:"stable_sha256"`
	ProviderHash string   `json:"provider_sha256"`
	RetainedHash string   `json:"retained_sha256"`
	Date         string   `json:"provider_date"`
	Default      string   `json:"default"`
	Previous     string   `json:"previous"`
	Codex        string   `json:"codex_fallback"`
	OpenAI       string   `json:"openai_fallback"`
	Fields       []string `json:"stable_fields"`
}

func main() {
	stable := flag.String("stable", "", "pinned Codex models.json")
	provider := flag.String("provider", "", "approved openai-codex metadata export")
	write := flag.Bool("write", false, "update the tracked files after checking both pins")
	check := flag.Bool("check", false, "fail if the generated files would change")
	flag.Parse()
	if flag.NArg() != 0 || *stable == "" || *provider == "" || (*write && *check) {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*stable, *provider, *write, *check, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(stable, provider string, write, check bool, log io.Writer) error {
	var p policy
	pin, err := os.ReadFile(policyPath)
	if err != nil {
		return err
	}
	if err = strict(pin, &p); err != nil {
		return fmt.Errorf("%s: %w", policyPath, err)
	}
	tag, err := os.ReadFile(stable)
	if err != nil {
		return err
	}
	export, err := os.ReadFile(provider)
	if err != nil {
		return err
	}
	old, err := os.ReadFile(bundlePath)
	if err != nil {
		return err
	}
	files, err := generate(log, p, tag, export, old)
	if err != nil {
		return err
	}
	changed := false
	for _, path := range []string{bundlePath, fixturePath, defaultsPath} {
		have, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if bytes.Equal(files[path], have) {
			continue
		}
		changed = true
		fmt.Fprintf(log, "change %s\n", path)
		if write {
			if err := replace(path, files[path]); err != nil {
				return err
			}
		}
	}
	if check && changed {
		return errors.New("generated catalog files are out of date")
	}

	return nil
}

func strict(data []byte, out any) error {
	return jsonv2.Unmarshal(data, out, jsonv2.RejectUnknownMembers(true))
}

func generate(log io.Writer, p policy, tag, export, old []byte) (map[string][]byte, error) {
	if !regexp.MustCompile(`^rust-v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`).MatchString(p.Tag) ||
		!regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(p.Commit) {
		return nil, errors.New("pin a stable rust-vX.Y.Z tag and its full commit")
	}
	if _, err := time.Parse(time.DateOnly, p.Date); err != nil {
		return nil, fmt.Errorf("provider date: %w", err)
	}
	stableHash := fmt.Sprintf("%x", sha256.Sum256(tag))
	providerHash := fmt.Sprintf("%x", sha256.Sum256(export))
	fmt.Fprintf(log, "%s @ %s\nstable_sha256 %s\nprovider_sha256 %s\n", p.Tag, p.Commit, stableHash, providerHash)
	fmt.Fprintf(log, "proposed client_version %s (current %s); review compatibility separately\n",
		strings.TrimPrefix(p.Tag, "rust-v"), models.CodexClientVersion)
	changed := schemaDiff(log, tag, p.Fields)
	list, fixture, err := combine(log, tag, export, old)
	if err != nil {
		return nil, err
	}
	retained, err := retainedHash(list, fixture)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "retained_sha256 %s\n", retained)
	if retained != p.RetainedHash {
		return nil, errors.New("review the retained metadata and its digest in catalog-sources.json")
	}
	defaults, err := p.references(list)
	if err != nil {
		return nil, err
	}
	if changed || stableHash != p.StableHash || providerHash != p.ProviderHash {
		return nil, errors.New("review the schema, source hashes and policy before updating catalog-sources.json")
	}
	out, err := encodeBundled(list)
	if err != nil {
		return nil, err
	}
	if err := checkRoundTrip(list, out); err != nil {
		return nil, err
	}
	expected, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(log, "%d models, no entries dropped\n", len(list))

	return map[string][]byte{bundlePath: out, fixturePath: append(expected, '\n'), defaultsPath: defaults}, nil
}

// retainedHash binds the full metadata of earlier entries to the reviewed
// policy. The generated catalog alone must not authorize its own edits.
func retainedHash(list []models.Model, fixture []expectation) (string, error) {
	retained := make([]models.Model, 0)
	for i, f := range fixture {
		if f.From == "retained" {
			retained = append(retained, list[i])
		}
	}
	data, err := json.Marshal(retained)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// Compare the runtime metadata export. An empty plan, tier or effort
// list and an omitted one describe the same catalog entry.
func checkRoundTrip(list []models.Model, encoded []byte) error {
	// This output also becomes a strict input to the next generation.
	if _, err := models.ParseCodexExport(encoded); err != nil {
		return err
	}
	parsed, err := models.ParseCodex(encoded)
	if err != nil {
		return err
	}
	want, err := json.Marshal(list)
	if err != nil {
		return err
	}
	got, err := json.Marshal(parsed)
	if err != nil {
		return err
	}
	if !bytes.Equal(want, got) {
		return errors.New("generated catalog does not round-trip through the runtime parser")
	}

	return nil
}

func (p policy) references(list []models.Model) ([]byte, error) {
	found := make(map[string]bool)
	for _, m := range list {
		found[m.ID] = true
	}
	for _, id := range []string{p.Default, p.Previous, p.Codex, p.OpenAI} {
		if !found[id] {
			return nil, fmt.Errorf("policy model %q is absent", id)
		}
	}

	return format.Source(fmt.Appendf(nil, `// Code generated by modelgen from catalog-sources.json. DO NOT EDIT.

package app

// The owner chooses the default and fallbacks independently of catalog order.
// GPT-6.3 Astra came from the provider list in item 167. Codex rust-v0.177.1
// did not list it.
const (
	DefaultCodexModel = %q
	PreviousCodexModel = %q
	FallbackCodexModel = %q
	OpenAIFallbackModel = %q
)
`, p.Default, p.Previous, p.Codex, p.OpenAI))
}

// replace writes a complete file before switching names. Repeating an
// interrupted update regenerates every missing or stale output.
func replace(path string, body []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".modelgen-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(body)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}

	return os.Rename(tmp.Name(), path)
}
