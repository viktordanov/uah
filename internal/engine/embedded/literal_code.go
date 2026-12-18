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

// environName is a variable that changes what a name runs or what Python
// or Node runs before the code (NODE_OPTIONS, PYTHONPATH): the exemption
// does not apply where one appears at all.
var environName = regexp.MustCompile(`\b(?:PATH|NODE_[A-Z_]*|PYTHON[A-Z_]*)\b`)

// shadowing are the builtins that change what a name runs (or, as
// builtin, reach one): a command with one among its words, also after
// builtin or command, gets no exemption.
var shadowing = []string{"alias", "hash", "enable", "builtin"}

// lookupTables are the variables a shell finds commands through: PATH,
// zsh's tied path array and its commands, functions and aliases tables,
// and Bash's BASH_CMDS and BASH_ALIASES. Assigning one, even as a
// declaration, withholds the exemption.
var lookupTables = []string{"PATH", "path", "commands", "functions", "aliases", "BASH_CMDS", "BASH_ALIASES"}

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

// literalCode returns, for each command in a desktop Bash command that
// passes Python or Node its code written out in full, the spans of the
// interpreter's name and of its code option. Only one closed shape counts
// (literalCall): the interpreter is the command word, the code is one
// single-quoted word after its code option, and every other word is bare.
// A command that does not parse, that defines a function, uses a
// shadowing builtin or assigns a lookupTables variable, which can change
// what a name runs, or that names PATH or a Python or Node variable
// anywhere (environName), which can change what runs before the code,
// gets no exemption. Matches of the inline-code patterns in these spans
// do not count (unreadableCommand); the code itself is still scanned by
// the other patterns.
func literalCode(command string) []span {
	if environName.MatchString(command) {
		return nil
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	var spans []span
	shadowed := false
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.FuncDecl:
			shadowed = true
		case *syntax.Assign:
			shadowed = shadowed || n.Name != nil && slices.Contains(lookupTables, n.Name.Value)
		case *syntax.Stmt:
			call, ok := n.Cmd.(*syntax.CallExpr)
			if !ok || len(call.Args) == 0 {
				break
			}
			shadowed = shadowed || slices.ContainsFunc(call.Args, func(w *syntax.Word) bool {
				name, _ := bare(w)
				return slices.Contains(shadowing, name)
			})
			if len(n.Redirs) == 0 && len(call.Assigns) == 0 {
				spans = append(spans, literalCall(call.Args)...)
			}
		}

		return !shadowed
	})
	if shadowed {
		return nil
	}

	return spans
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
	if len(w.Parts) != 1 {
		return false
	}
	q, ok := w.Parts[0].(*syntax.SglQuoted)

	return ok && !q.Dollar && q.Value != "" && !strings.HasPrefix(q.Value, "-")
}

func spanOf(n syntax.Node) span { return span{int(n.Pos().Offset()), int(n.End().Offset())} }
