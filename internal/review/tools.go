package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
)

// CommandTimeout bounds one of the reviewer's commands, Codex's default
// exec_command yield time. The reviewer cannot wait for a command that runs
// longer, so it is stopped.
const CommandTimeout = 10 * time.Second

// maxRounds caps the model calls of one review attempt, so a reviewer that
// keeps running commands fails closed before its deadline does.
const maxRounds = 12

// Runner runs one of the reviewer's commands read-only: in the read-only
// sandbox without network, with a temporary directory of the reviewer's
// own. workdir is the model's: absolute, relative to the workspace, or ""
// for the workspace. It returns the combined output and the exit code; err
// means the command did not run or did not finish within ctx.
type Runner func(ctx context.Context, command, workdir string) (output string, exit int, err error)

// execSchema is the parameters of execTool: Codex's cmd and workdir.
const execSchema = `{"type":"object","properties":{` +
	`"cmd":{"type":"string","description":"Shell command to execute."},` +
	`"workdir":{"type":"string","description":"Optional working directory to run the command in; defaults to the workspace."}` +
	`},"required":["cmd"],"additionalProperties":false}`

// execTool is the reviewer's one tool, after Codex's exec_command, which
// its reviewer gets in a read-only sandbox.
var execTool = llm.Tool{
	Type: llm.ToolFunction,
	Name: "exec_command",
	Description: "Runs a read-only shell command (/bin/sh) in the coding agent's environment and returns its output. " +
		"The command cannot write outside its temporary directory and has no network access. " +
		"It is stopped after 10 seconds.",
	Parameters: schema(execSchema),
}

// schema decodes a JSON schema written in this package.
func schema(text string) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		panic("review: bad tool schema: " + err.Error())
	}

	return out
}

// runCall runs one of the reviewer's tool calls and returns its result,
// with the evidence of a file read.
func runCall(ctx context.Context, run Runner, read Reader, call llm.ToolCall, l Limits) (llm.Item, *FileEvidence) {
	result := func(text string) llm.Item {
		return llm.Item{Type: llm.ItemToolResult, Data: llm.ToolResult{
			CallID: call.CallID, Output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: text}},
		}}
	}
	switch {
	case call.Name == readTool.Name && read != nil:
		text, evidence := readCall(ctx, read, call, l)

		return result(text), evidence
	case call.Name != execTool.Name || run == nil:
		return result("unsupported call: " + call.Name), nil
	}

	return result(execCall(ctx, run, call, l)), nil
}

// execCall runs an exec_command call and returns its result text.
func execCall(ctx context.Context, run Runner, call llm.ToolCall, l Limits) string {
	var args struct {
		Cmd     string `json:"cmd"`
		Workdir string `json:"workdir"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || strings.TrimSpace(args.Cmd) == "" {
		return "failed to parse function arguments: want {\"cmd\": \"...\"}"
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	out, exit, err := run(ctx, args.Cmd, args.Workdir)
	wall := time.Since(start).Seconds()
	if err != nil {
		return fmt.Sprintf("Wall time: %.1f seconds\nThe command failed: %v\nOutput:\n%s", wall, err, truncate(out, l.OutputBytes))
	}

	return fmt.Sprintf("Process exited with code %d\nWall time: %.1f seconds\nOutput:\n%s", exit, wall, truncate(out, l.OutputBytes))
}

// FileEvidence is a file the reviewer read with read_file: the absolute
// path it asked for, the file that path resolved to, and the SHA-256 of
// the whole file it read. An approval that relied on it can check that
// neither the path nor the file changed before the action runs.
type FileEvidence struct {
	Path, Resolved, Hash string
	// Partial is set when the reviewer did not see every line of the file
	// in full: no read showed it whole, and the ranges of its reads that
	// were not cut at the output budget do not cover it (covered).
	Partial bool
	// lines is the file's line count; first and last are the range this
	// read showed in full, none when the output budget cut it.
	lines, first, last int
}

// distinct drops repeated reads of one path at one content, keeping the
// first, so a file read in many pages is checked once.
func distinct(files []FileEvidence) []FileEvidence {
	type key struct{ path, resolved, hash string }
	seen := map[key]bool{}

	return slices.DeleteFunc(files, func(f FileEvidence) bool {
		k := key{f.Path, f.Resolved, f.Hash}
		if seen[k] {
			return true
		}
		seen[k] = true

		return false
	})
}

// covered sets Partial on each file the reads together did not show in
// full. Reads of one file at one content (Resolved, Hash) add up, so the
// reviewer can page through a file longer than the output budget.
func covered(files []FileEvidence) []FileEvidence {
	out := slices.Clone(files)
	for i := range out {
		var ranges [][2]int
		for _, f := range files {
			if f.Resolved == out[i].Resolved && f.Hash == out[i].Hash && f.first <= f.last {
				ranges = append(ranges, [2]int{f.first, f.last})
			}
		}
		slices.SortFunc(ranges, func(a, b [2]int) int { return a[0] - b[0] })
		next := 1 // the first line not yet seen
		for _, r := range ranges {
			if r[0] <= next {
				next = max(next, r[1]+1)
			}
		}
		out[i].Partial = next <= out[i].lines
	}

	return out
}

// ErrFileTooLarge is a Reader's error for a file larger than it reads.
var ErrFileTooLarge = errors.New("the file is larger than 1 MiB")

// Reader reads one whole file for the reviewer, read-only as its commands
// run: path is absolute or relative to the workspace. It returns the
// absolute path asked for, the path it resolved to, and the content.
type Reader func(ctx context.Context, path string) (asked, resolved string, data []byte, err error)

// readSchema is the parameters of readTool.
const readSchema = `{"type":"object","properties":{` +
	`"path":{"type":"string","description":"File to read: absolute, or relative to the workspace."},` +
	`"offset":{"type":"integer","description":"Optional first line to show, from 1."},` +
	`"limit":{"type":"integer","description":"Optional number of lines to show."}` +
	`},"required":["path"],"additionalProperties":false}`

// readTool reads a file and pins what was read for the approval.
var readTool = llm.Tool{
	Type: llm.ToolFunction,
	Name: "read_file",
	Description: "Reads a file in the coding agent's environment, read-only, and returns its lines (offset and limit select a range). " +
		"uah records the file's hash: an approval that relies on it is refused if the file changes before the action runs.",
	Parameters: schema(readSchema),
}

// readCall runs a read_file call and returns its result and, when the
// file was read, its evidence.
func readCall(ctx context.Context, read Reader, call llm.ToolCall, l Limits) (string, *FileEvidence) {
	var args struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || strings.TrimSpace(args.Path) == "" {
		return "failed to parse function arguments: want {\"path\": \"...\"}", nil
	}
	ctx, cancel := context.WithTimeout(ctx, CommandTimeout)
	defer cancel()
	asked, resolved, data, err := read(ctx, args.Path)
	switch {
	case errors.Is(err, ErrFileTooLarge):
		// Never covered: an approval that follows goes to the user.
		return "uah did not read " + args.Path + ": " + err.Error() + ". Its content cannot be pinned; deny an action that depends on it.",
			&FileEvidence{Path: args.Path, Partial: true, lines: 1, first: 1}
	case err != nil:
		return "uah could not read " + args.Path + ": " + err.Error(), nil
	}
	sum := sha256.Sum256(data)
	evidence := &FileEvidence{Path: asked, Resolved: resolved, Hash: hex.EncodeToString(sum[:]), first: 1}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	first := max(args.Offset, 1)
	last := len(lines)
	if args.Limit > 0 {
		last = min(last, first-1+args.Limit)
	}
	evidence.lines = len(lines)
	shown := ""
	if first <= last {
		shown = strings.Join(lines[first-1:last], "")
		if l.OutputBytes <= 0 || len(shown) <= l.OutputBytes {
			evidence.first, evidence.last = first, last
		}
	}
	evidence.Partial = covered([]FileEvidence{*evidence})[0].Partial
	head := fmt.Sprintf("File: %s (%d lines, showing %d-%d)\n", resolved, len(lines), first, last)

	return head + truncate(shown, l.OutputBytes), evidence
}
