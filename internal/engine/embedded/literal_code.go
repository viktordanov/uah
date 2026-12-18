package embedded

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// span is a byte range of a command.
type span struct{ from, to int }

// literalInterpreter is a Python or Node the exemption covers, by name.
// Shells are not covered: dynamicCode already leaves a shell's
// single-quoted -c code to the reviewer.
var literalInterpreter = regexp.MustCompile(`^(?:python(?:3(?:\.[0-9]+)?)?|node)$`)

// dataStages are the commands another pipeline stage may run, by bare
// name: they read and print data, and neither run code from their input
// or arguments, as an interpreter, env, xargs, find, sed or awk can, nor
// write files the interpreter could load, as tee, sort -o or uniq can
// (rg --pre and sort --compress-program run programs). uah runs only as
// uah tool. jq -f reads a jq program from a file, but jq can neither run
// a program nor write a file, so it stays.
var dataStages = []string{
	"uah", "cat", "echo", "printf", "jq", "grep", "head", "tail", "cut", "tr", "wc", "column",
}

// absoluteCommand is a bare absolute path to a command.
var absoluteCommand = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

// bareWord is an unquoted word no shell expands. It does not start with
// = (zsh's =cmd).
var bareWord = regexp.MustCompile(`^[A-Za-z0-9_./:@,+-][A-Za-z0-9_./:@,+=-]*$`)

// The interpreters literalCode covers.
const (
	kindPython = "python"
	kindNode   = "node"
)

// codeOptions are the options that take the code as the next word.
var codeOptions = map[string][]string{
	kindPython: {"-c"},
	kindNode:   {"-e", "--eval", "-p", "--print"},
}

// leadingOptions are the options allowed before the code option: none
// loads other code or takes an operand.
var leadingOptions = map[string][]string{
	kindPython: {"-u", "-B", "-E", "-I", "-s", "-S", "-O", "-OO", "-q", "-b", "-bb"},
	kindNode:   {"--no-warnings", "--input-type=module", "--input-type=commonjs"},
}

// literalCode returns, when a desktop Bash command passes Python or Node
// its code written out in full, the spans of each such interpreter's name
// and code option. The whole command must be exactly one pipeline
// (pipelineCalls): one statement, no ;, &&, || or & and no newlines
// between statements, no redirections, here-documents or here-strings,
// no assignments, no subshells, blocks, functions, substitutions or
// arithmetic, and every stage a simple call. A stage is either an
// interpreter in literalCall's shape or a data command (dataStage) whose
// words are all bare or plain single-quoted, which expand nothing. Each stage of a pipeline
// runs in a process of its own, so nothing another stage does can change
// what the interpreter's name resolves to or what runs before its code;
// a sequence could (a function, alias, hash, PATH or NODE_OPTIONS set
// first), so it gets no exemption. A command that does not parse gets
// none either, nor one with a comment (hasComment). Matches of the inline-code patterns in these spans do not
// count (unreadableCommand); the code itself is still scanned by the
// other patterns.
func literalCode(command string) []span {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash), syntax.KeepComments(true)).Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) != 1 || hasComment(file) {
		return nil
	}
	calls := pipelineCalls(file.Stmts[0])
	var spans []span
	for _, call := range calls {
		if code := literalCall(call.Args); code != nil {
			spans = append(spans, code...)

			continue
		}
		if dataStage(call.Args) {
			continue
		}

		return nil
	}

	return spans
}

// dataStage reports whether a pipeline stage's words run a command from
// dataStages, named bare, with words that are bare or plain
// single-quoted.
func dataStage(args []*syntax.Word) bool {
	name, ok := bare(args[0])
	if !ok || !slices.Contains(dataStages, name) || slices.ContainsFunc(args, notPlainWord) {
		return false
	}
	if name == "uah" {
		if len(args) < 2 {
			return false
		}
		sub, _ := bare(args[1])

		return sub == "tool"
	}

	return true
}

// hasComment reports whether a command has a comment. A shell ends a
// comment at a newline even after a backslash, but joined continuations
// and the parser both fold the next line into it, which would hide a
// statement.
func hasComment(file *syntax.File) bool {
	found := len(file.Last) > 0
	syntax.Walk(file, func(node syntax.Node) bool {
		if _, ok := node.(*syntax.Comment); ok {
			found = true
		}

		return !found
	})

	return found
}

// notPlainWord reports a word that is neither bare nor plain
// single-quoted.
func notPlainWord(w *syntax.Word) bool {
	_, isBare := bare(w)
	_, quoted := singleQuoted(w)

	return !isBare && !quoted
}

// pipelineCalls is the calls of a statement that is a plain pipeline of
// simple calls joined by |, without redirections, assignments, negation
// or backgrounding, or nil.
func pipelineCalls(stmt *syntax.Stmt) []*syntax.CallExpr {
	if len(stmt.Redirs) > 0 || stmt.Negated || stmt.Background || stmt.Coprocess {
		return nil
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 || len(cmd.Args) == 0 {
			return nil
		}

		return []*syntax.CallExpr{cmd}
	case *syntax.BinaryCmd:
		if cmd.Op != syntax.Pipe {
			return nil
		}
		left, right := pipelineCalls(cmd.X), pipelineCalls(cmd.Y)
		if left == nil || right == nil {
			return nil
		}

		return append(left, right...)
	}

	return nil
}

// literalCall is the spans of the interpreter's name and its code option
// when a command's words take the exemption's shape: a Python or Node
// name, bare or as an absolute path; leading options from
// leadingOptions; a code option from codeOptions and its code, the
// command's only quoted word, in single quotes (codeWord); then, for
// Python only, bare words (its arguments). Node reads words after the code
// too, as options or as its inspect subcommand.
func literalCall(args []*syntax.Word) []span {
	kind := interpreterKind(args[0])
	if kind == "" {
		return nil
	}
	i := 1
	for i < len(args) {
		word, ok := bare(args[i])
		if !ok || !slices.Contains(leadingOptions[kind], word) {
			break
		}
		i++
	}
	if i+1 >= len(args) {
		return nil
	}
	if option, ok := bare(args[i]); !ok || !slices.Contains(codeOptions[kind], option) || !codeWord(args[i+1]) {
		return nil
	}
	if kind == kindNode && len(args) > i+2 {
		return nil
	}
	for _, w := range args[i+2:] {
		if _, ok := bare(w); !ok {
			return nil
		}
	}

	return []span{spanOf(args[0]), spanOf(args[i])}
}

// interpreterKind is "python" or "node" for a command word that names one
// as a bare name or a bare absolute path, else "".
func interpreterKind(w *syntax.Word) string {
	name, ok := bare(w)
	if !ok {
		return ""
	}
	if strings.HasPrefix(name, "/") {
		if !absoluteCommand.MatchString(name) {
			return ""
		}
		name = path.Base(name)
	}
	if !literalInterpreter.MatchString(name) {
		return ""
	}
	if strings.HasPrefix(name, kindNode) {
		return kindNode
	}

	return kindPython
}

// bare is a word's text when it is one unquoted bareWord.
func bare(w *syntax.Word) (string, bool) {
	if len(w.Parts) != 1 {
		return "", false
	}
	lit, ok := w.Parts[0].(*syntax.Lit)
	if !ok || !bareWord.MatchString(lit.Value) {
		return "", false
	}

	return lit.Value, true
}

// codeWord reports whether a word is one plain single-quoted string that
// is code: not empty and not starting with "-". Node's -p takes an
// optional expression, so with an empty one or '-' it evaluates its input.
func codeWord(w *syntax.Word) bool {
	code, ok := singleQuoted(w)

	return ok && code != "" && !strings.HasPrefix(code, "-")
}

// singleQuoted is a word's text when it is one plain single-quoted string.
func singleQuoted(w *syntax.Word) (string, bool) {
	if len(w.Parts) != 1 {
		return "", false
	}
	q, ok := w.Parts[0].(*syntax.SglQuoted)
	if !ok || q.Dollar {
		return "", false
	}

	return q.Value, true
}

func spanOf(n syntax.Node) span { return span{int(n.Pos().Offset()), int(n.End().Offset())} }
