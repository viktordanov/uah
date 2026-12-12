package main

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
)

func (a asset) compare(ctx context.Context, root *os.Root, base, candidate []byte, details bool) (entry, error) {
	local, err := readFile(root, a.Local)
	if err != nil {
		return entry{}, err
	}
	e := entry{ID: a.ID, Kind: a.Kind, Path: a.Path, Selector: a.Selector, Status: unchanged, Local: a.Local, LocalSHA: digest(local), Adaptation: a.Adaptation, WireTest: a.WireTest}
	if a.LocalSHA != "" && a.LocalSHA != e.LocalSHA {
		e.block("local_drift", "Local content differs from its reviewed digest")
	}
	if a.WireTest != "" {
		if err := checkTest(root, a.WireTest); err != nil {
			e.block("missing_test", err.Error())
		}
	}
	a.guards(&e, local, "local")
	switch a.Kind {
	case "catalog":
		err = a.catalog(&e, base, candidate, local)
	case "tool":
		err = a.tool(ctx, &e, base, candidate, local, details)
	case "prompt":
		err = a.prompt(ctx, root, &e, base, candidate, local, details)
	default:
		err = a.text(ctx, &e, base, candidate, local, details)
	}

	return e, err
}

// Keep the wire test visible in the queue. An unchanged source declaration
// is not evidence that the provider still receives the same request.
func checkTest(root *os.Root, spec string) error {
	file, name, ok := strings.Cut(spec, "#")
	if !ok || !strings.HasSuffix(file, "_test.go") || !strings.HasPrefix(name, "Test") {
		return fmt.Errorf("invalid Go test reference %q", spec)
	}
	data, err := readFile(root, file)
	if err != nil {
		return err
	}
	f, err := parser.ParseFile(token.NewFileSet(), file, data, parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("parse wire test: %w", err)
	}
	for _, decl := range f.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
			return nil
		}
	}

	return fmt.Errorf("test not found: %s", spec)
}

func (a asset) guards(e *entry, data []byte, which string) {
	for _, keep := range a.Keep {
		if !bytes.Contains(data, []byte(keep)) {
			e.block("adaptation", fmt.Sprintf("%s is missing %q", which, keep))
		}
	}
	for _, omit := range a.Omit {
		if bytes.Contains(data, []byte(omit)) {
			e.block("adaptation", fmt.Sprintf("%s contains excluded %q", which, omit))
		}
	}
}

func (a asset) watch(e *entry, base, candidate []byte) {
	for _, term := range a.Watch {
		before, after := bytes.Count(base, []byte(term)), bytes.Count(candidate, []byte(term))
		if before != after {
			e.changed(change{Field: strconv.Quote(term), Base: strconv.Itoa(before), Candidate: strconv.Itoa(after), Decision: "occurrences"})
		}
	}
}

// Compare complete declarations, ignoring indentation. A mention of the
// old name in a comment must not mask a renamed or removed selector.
func (a asset) declarations(data []byte) map[string]int {
	before, after, _ := strings.Cut(a.Selector, "\""+a.UpstreamName+"\"")
	names := map[string]int{}
	for line := range strings.SplitSeq(string(data), "\n") {
		tail, ok := strings.CutPrefix(strings.TrimSpace(line), before+"\"")
		if !ok {
			continue
		}
		if name, ok := strings.CutSuffix(tail, "\""+after); ok && identifier.MatchString(name) {
			names[name]++
		}
	}

	return names
}

func (a asset) checkTool(e *entry, base, candidate []byte) {
	before, after := a.declarations(base), a.declarations(candidate)
	if before[a.UpstreamName] != 1 {
		e.block("missing_selector", "Expected one base declaration for "+a.UpstreamName)

		return
	}
	if after[a.UpstreamName] == 1 {
		return
	}
	if after[a.UpstreamName] == 0 {
		var added []string
		for name := range after {
			if before[name] == 0 {
				added = append(added, name)
			}
		}
		if len(added) == 1 && after[added[0]] == 1 {
			e.block("tool_renamed", "Inspect the renamed declaration and preserve "+a.LocalName)
			e.changed(change{Field: "name", Base: a.UpstreamName, Candidate: added[0], Local: a.LocalName, Decision: "possible rename"})

			return
		}
	}
	e.block("missing_selector", "Expected one candidate declaration for "+a.UpstreamName)
}

func (a asset) tool(ctx context.Context, e *entry, base, candidate, local []byte, details bool) error {
	a.checkTool(e, base, candidate)
	if !bytes.Contains(local, []byte(a.LocalName)) {
		e.block("adaptation", "Missing local tool "+a.LocalName)
	}
	e.Reapply = "Keep " + a.LocalName
	if a.LocalName != a.UpstreamName {
		e.Reapply += " for " + a.UpstreamName
	}
	e.Reapply += " and verify the wire contract"
	if bytes.Equal(base, candidate) {
		return nil
	}
	e.changed(change{Field: "source", Base: digest(base)[:12], Candidate: digest(candidate)[:12], Local: a.LocalName, Decision: "inspect implementation"})
	a.watch(e, base, candidate)
	if details {
		diff, err := upstreamDiff(ctx, base, candidate)
		e.UpstreamDiff = diff

		return err
	}

	return nil
}

func (a asset) prompt(ctx context.Context, root *os.Root, e *entry, base, candidate, local []byte, details bool) error {
	e.Selector = fmt.Sprintf("models[slug=%q].model_messages.instructions_template", a.Selector)
	old, err := template(base, a.Selector)
	if err != nil {
		e.block("missing_selector", "base: "+err.Error())

		return nil
	}
	current, err := template(candidate, a.Selector)
	if err != nil {
		e.block("missing_selector", "candidate: "+err.Error())

		return nil
	}
	ref, err := readFile(root, a.Reference)
	if err != nil {
		return err
	}
	if !bytes.Equal(ref, old) {
		e.block("reference_drift", "Verbatim reference differs from selected base prompt")

		return nil
	}

	return a.text(ctx, e, old, current, local, details)
}

func (a asset) text(ctx context.Context, e *entry, base, candidate, local []byte, details bool) error {
	if bytes.Equal(base, candidate) {
		if e.Status == blocked {
			return nil
		}
		e.Reapply = "Keep the local copy"
		e.PreviewSHA = digest(local)

		return nil
	}
	e.changed(change{Field: "text", Base: digest(base)[:12], Candidate: digest(candidate)[:12], Decision: "inspect wording"})
	a.watch(e, base, candidate)
	if e.Status == blocked {
		return nil // never suggest an unverified adaptation
	}
	preview, err := mergeText(ctx, base, candidate, local, details)
	if err != nil {
		return err
	}
	e.UpstreamDiff, e.PreviewDiff = preview.upstream, preview.diff
	if preview.conflicts > 0 {
		e.block("conflict", fmt.Sprintf("%d three-way merge conflict(s). Inspect --details", preview.conflicts))
		e.Reapply = "Manual resolution required"

		return nil
	}
	a.guards(e, preview.merged, "preview")
	if e.Status != blocked {
		e.PreviewSHA = digest(preview.merged)
		e.Reapply = "Clean three-way preview. Review before adopting"
	}

	return nil
}
