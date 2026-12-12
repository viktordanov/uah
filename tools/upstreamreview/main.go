// Command upstreamreview compares two pinned, local Codex snapshots.
// It prints a review queue. It never accepts a change or edits the checkout.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const (
	unchanged = "unchanged"
	review    = "review"
	blocked   = "blocked"
)

type report struct {
	Repository string  `json:"repository"`
	License    string  `json:"license"`
	Base       release `json:"base"`
	Candidate  release `json:"candidate"`
	Verified   []pin   `json:"verified"`
	Queue      []entry `json:"queue"`
	Blocked    int     `json:"blocked"`
}

type entry struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Path         string   `json:"path"`
	Selector     string   `json:"selector,omitempty"`
	Local        string   `json:"local"`
	LocalSHA     string   `json:"local_sha256"`
	Adaptation   string   `json:"adaptation"`
	WireTest     string   `json:"wire_test,omitempty"`
	Changes      []change `json:"changes,omitempty"`
	Issues       []issue  `json:"issues,omitempty"`
	Reapply      string   `json:"reapply,omitempty"`
	PreviewSHA   string   `json:"preview_sha256,omitempty"`
	UpstreamDiff string   `json:"upstream_diff,omitempty"`
	PreviewDiff  string   `json:"preview_diff,omitempty"`
}

type change struct {
	Field     string `json:"field"`
	Base      string `json:"base"`
	Candidate string `json:"candidate"`
	Local     string `json:"local,omitempty"`
	Decision  string `json:"decision"`
}

type issue struct {
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

func (e *entry) block(code, detail string) {
	e.Status = blocked
	e.Issues = append(e.Issues, issue{Code: code, Detail: detail})
}

func (e *entry) changed(c change) {
	if e.Status == unchanged {
		e.Status = review
	}
	e.Changes = append(e.Changes, c)
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errs io.Writer) int {
	flags := flag.NewFlagSet("upstreamreview", flag.ContinueOnError)
	flags.SetOutput(errs)
	root := flags.String("root", ".", "uah checkout with the approved adaptations")
	fixtures := flags.String("fixtures", "", "offline snapshots named by peeled commit, with refs.txt")
	file := flags.String("manifest", "", "review manifest (default: embedded manifest.json)")
	details := flags.Bool("details", false, "include unified upstream and three-way preview diffs")
	asJSON := flags.Bool("json", false, "print deterministic JSON")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}

		return 2
	}
	if flags.NArg() != 0 || *fixtures == "" {
		flags.Usage()

		return 2
	}
	r, err := queue(ctx, *root, *fixtures, *file, *details)
	if err == nil {
		err = writeReport(out, r, *asJSON)
	}
	if err != nil {
		fmt.Fprintln(errs, "upstreamreview:", printable(err.Error()))

		return 2
	}
	if r.Blocked > 0 {
		return 1
	}

	return 0
}

func queue(ctx context.Context, root, fixtures, file string, details bool) (report, error) {
	data := defaultManifest
	if file != "" {
		dir, err := os.OpenRoot(filepath.Dir(file))
		if err != nil {
			return report{}, fmt.Errorf("open manifest directory: %w", err)
		}
		defer dir.Close()
		data, err = readFile(dir, filepath.Base(file))
		if err != nil {
			return report{}, err
		}
	}
	m, err := parseManifest(data)
	if err != nil {
		return report{}, err
	}
	src, err := os.OpenRoot(fixtures)
	if err != nil {
		return report{}, fmt.Errorf("open fixtures: %w", err)
	}
	defer src.Close()
	local, err := os.OpenRoot(root)
	if err != nil {
		return report{}, fmt.Errorf("open checkout: %w", err)
	}
	defer local.Close()
	base, err := m.load(src, m.Base)
	if err != nil {
		return report{}, err
	}
	candidate, err := m.load(src, m.Candidate)
	if err != nil {
		return report{}, err
	}
	if err := checkLicense(local, base, candidate); err != nil {
		return report{}, err
	}
	result := report{Repository: m.Source, License: m.License, Base: m.Base, Candidate: m.Candidate, Verified: m.Files}
	for _, a := range m.Assets {
		e, err := a.compare(ctx, local, base[a.Path], candidate[a.Path], details)
		if err != nil {
			return report{}, fmt.Errorf("%s: %w", a.ID, err)
		}
		result.Queue = append(result.Queue, e)
		if e.Status == blocked {
			result.Blocked++
		}
	}

	return result, nil
}

// Plain output never sends terminal escapes or directional overrides from
// downloaded text. JSON preserves the source values for other tools.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf)) {
			return '�'
		}

		return r
	}, s)
}

func brief(value string) string {
	runes := []rune(value)
	if len(runes) <= 120 {
		return value
	}

	return string(runes[:100]) + "… [" + digest([]byte(value))[:12] + "]"
}

func writeReport(out io.Writer, r report, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")

		return enc.Encode(r)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n%s %s\n%d files verified at both commits · %s · %d blocked\n", r.Base.Tag, r.Base.Commit, r.Candidate.Tag, r.Candidate.Commit, len(r.Verified), r.License, r.Blocked)
	for _, e := range r.Queue {
		fmt.Fprintf(&b, "\n%-10s %s   %s\n", e.Status, e.ID, e.Local)
		if e.Status == unchanged {
			continue
		}
		fmt.Fprintf(&b, "  %s\n", e.Adaptation)
		for _, c := range e.Changes {
			fmt.Fprintf(&b, "  %s  %s -> %s", c.Field, brief(c.Base), brief(c.Candidate))
			if c.Local != "" {
				fmt.Fprintf(&b, "  (uah %s)", brief(c.Local))
			}
			fmt.Fprintf(&b, "  %s\n", c.Decision)
		}
		for _, i := range e.Issues {
			fmt.Fprintf(&b, "  ! %s  %s\n", i.Code, i.Detail)
		}
		if e.Reapply != "" {
			fmt.Fprintf(&b, "  %s\n", e.Reapply)
		}
		if e.WireTest != "" {
			fmt.Fprintf(&b, "  Verify with %s\n", e.WireTest)
		}
		b.WriteString(e.UpstreamDiff)
		b.WriteString(e.PreviewDiff)
	}
	_, err := io.WriteString(out, printable(b.String()))

	return err
}
