// Package instructions finds instruction files (AGENTS.md, as Codex does) and
// builds the host prompt for the runner. The runner reads no
// instruction files itself, and setting its system prompt replaces its own
// host prompt, so the base instructions (uah's DefaultPrompt, or a
// model_instructions_file) are kept in front, and Codex's
// <environment_context> follows the instruction files.
package instructions

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// DefaultMaxBytes caps the assembled instructions, as Codex does.
const DefaultMaxBytes = 32 * 1024

// RunnerHostPrompt is unreal-agent-runner's default host prompt
// (cmd/internal/agentrunner/run.go, unchanged from v0.1.1 to v0.2.0), kept
// verbatim. uah's default before
// DefaultPrompt; `uah prompts init` writes it as system-runner.md.
const RunnerHostPrompt = `You are an AI agent running inside an isolated sandbox container.

## Guidelines
- Save output files to the workspace root.
- For large datasets, inspect a sample first before processing everything.
`

// File is one instruction file.
type File struct {
	Path  string
	Bytes int
	// Includes are the files Assemble expanded into this one from its @
	// lines, in order.
	Includes      []string
	userWorkspace string // set on the optional user file by Discover
}

// Options are Codex's AGENTS.md settings (codex-rs/core/src/agents_md.rs).
type Options struct {
	// FallbackFilenames are tried after AGENTS.override.md and AGENTS.md in
	// each directory, in order; Codex's project_doc_fallback_filenames,
	// empty by default.
	FallbackFilenames []string
	// RootMarkers find the project root by walking up from the workspace;
	// Codex's project_root_markers. Nil means [".git"]; an empty list
	// disables walking up.
	RootMarkers []string
}

// Discover lists instruction files in the order they apply: the user file
// first, then one file per directory from the project root down to the
// workspace. In each directory it takes AGENTS.override.md, else AGENTS.md,
// else the first fallback that exists. userFiles are candidates for the user
// file, first match wins.
func Discover(workspace string, userFiles []string, opts Options) ([]File, error) {
	var files []File
	for _, p := range userFiles {
		if f, ok, err := stat(p); err != nil {
			return nil, err
		} else if ok {
			files = append(files, f)

			break
		}
	}
	dirs, err := ProjectDirs(workspace, opts.RootMarkers)
	if err != nil {
		return nil, err
	}
	if len(files) > 0 {
		files[0].userWorkspace = dirs[len(dirs)-1]
	}
	names := append([]string{"AGENTS.override.md", "AGENTS.md"}, opts.FallbackFilenames...)
	for _, dir := range dirs {
		for _, name := range names {
			if name == "" || strings.ContainsAny(name, `/\`) {
				continue // Codex ignores fallbacks that are paths
			}
			f, ok, err := stat(filepath.Join(dir, name))
			if err != nil {
				return nil, err
			}
			if ok {
				files = append(files, f)

				break
			}
		}
	}

	return files, nil
}

// ProjectDirs returns the directories from the project root (the nearest
// ancestor holding one of markers; nil means .git) down to the workspace, or
// just the workspace when no ancestor has a marker or markers is empty.
func ProjectDirs(workspace string, markers []string) ([]string, error) {
	abs, err := filepath.Abs(workspace)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve workspace: %w", err)
	}
	if markers == nil {
		markers = []string{".git"}
	}
	if len(markers) == 0 {
		return []string{abs}, nil
	}
	var chain []string
	for dir := abs; ; dir = filepath.Dir(dir) {
		chain = append(chain, dir)
		if hasMarker(dir, markers) {
			break
		}
		if filepath.Dir(dir) == dir {
			return []string{abs}, nil
		}
	}
	// chain runs workspace -> root; reverse it to root -> workspace.
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}

	return chain, nil
}

func hasMarker(dir string, markers []string) bool {
	for _, m := range markers {
		if _, err := os.Stat(filepath.Join(dir, m)); err == nil {
			return true
		}
	}

	return false
}

func stat(path string) (File, bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, false, nil
	}
	if err != nil {
		return File{}, false, fmt.Errorf("failed to read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return File{}, false, nil
	}

	return File{Path: path, Bytes: int(info.Size())}, true, nil
}

// Assemble joins the files in order under headers naming each path, with
// their @ lines expanded (includer). It stops before the file that would
// pass maxBytes; a first file larger than the cap is cut. used lists the
// files included, each with the files expanded into it.
func Assemble(files []File, maxBytes int) (text string, used []File, truncated bool, err error) {
	return AssembleForScope(files, maxBytes, nil)
}

// AssembleForScope also remembers the user's share of the include budget
// for project refreshes. Only startup reads the user's instruction files.
func AssembleForScope(files []File, maxBytes int, scope *Scope) (text string, used []File, truncated bool, err error) {
	if scope != nil {
		scope.Initial = nil
		scope.startup = startupBlocks{}
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	x := newIncluder(files)
	var b strings.Builder
	var userBytes int
	for _, f := range files {
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return "", nil, false, fmt.Errorf("failed to read %s: %w", f.Path, err)
		}
		var body string
		body, f.Includes, err = x.expand(strings.TrimSpace(string(data)), f.Path, 0)
		if err != nil {
			return "", nil, false, fmt.Errorf("expand instructions from %q: %w", f.Path, err)
		}
		if scope != nil && f.userWorkspace != "" {
			// Discover places the optional user block first. A complete
			// expansion ends in ASCII, so UTF-8 clipping cannot split its footer.
			visible := maxBytes - len("## "+f.Path+"\n\n")
			scope.Initial = x.initialIncludes(scope.Root, f.userWorkspace, f.Path, visible)
		}
		if body == "" {
			continue // Codex skips blank files
		}
		block := fmt.Sprintf("## %s\n\n%s\n", f.Path, body)
		if f.userWorkspace != "" {
			userBytes = len(block)
		}
		if b.Len()+len(block) > maxBytes {
			truncated = true
			if b.Len() == 0 {
				cut := block[:maxBytes]
				for !utf8.ValidString(cut) {
					cut = cut[:len(cut)-1]
				}
				b.WriteString(cut)
				used = append(used, f)
			}

			break
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(block)
		used = append(used, f)
	}

	text = b.String()
	if scope != nil && text != "" {
		// HostPrompt strips final newlines, even on a clipped block.
		body := strings.TrimRight(text, "\n")
		scope.startup = startupBlocks{size: len(body), user: min(userBytes, len(body)), digest: includeKey(body)}
	}

	return text, used, truncated, nil
}

type startupBlocks struct {
	size, user int
	digest     string
}

// StartupSections returns the user and project blocks assembled for this
// scope, even when both were discovered under the project root. Match
// the exact assembled text so headings in a custom base, the files or
// appended role instructions cannot move the boundary.
func (s Scope) StartupSections(prompt string) (user, project string, ok bool) {
	b := s.startup
	for b.size > 0 {
		_, rest, found := strings.Cut(prompt, "\n"+ProjectHeader+"\n")
		if !found || len(rest) < b.size {
			break
		}
		if includeKey(rest[:b.size]) == b.digest {
			return strings.TrimSpace(rest[:b.user]), strings.TrimSpace(rest[b.user:b.size]), true
		}
		prompt = rest
	}

	return "", "", false
}

// ProjectHeader starts the instructions part of the system prompt, after
// the base instructions.
const ProjectHeader = "# Project instructions\n\nFollow these instructions from the project and the user. Later files are more specific and take precedence.\n"

// HasProject reports whether a system prompt holds the project's
// instructions, under ProjectHeader as HostPrompt puts them.
func HasProject(prompt string) bool { return strings.Contains(prompt, "\n"+ProjectHeader) }

// HostPrompt builds the runner's system prompt: the base instructions
// (model_instructions_file's text, or DefaultPrompt when base is ""), the
// instructions under ProjectHeader when there are any, and environment
// (an <environment_context> block, or "") last.
func HostPrompt(base, instructions, environment string) string {
	if base == "" {
		base = DefaultPrompt
	}
	prompt := strings.TrimRight(base, "\n") + "\n"
	if strings.TrimSpace(instructions) != "" {
		prompt += "\n" + ProjectHeader + "\n" + strings.TrimRight(instructions, "\n") + "\n"
	}
	if environment != "" {
		prompt += "\n" + strings.TrimRight(environment, "\n") + "\n"
	}

	return prompt
}
