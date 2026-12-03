package evalrun

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// shellWords splits a shell command into words and operators: quotes and
// backslashes as the shell reads them, and ;, &&, ||, |, &, newlines and
// redirections (>, >>, 2>, &>) as words of their own. It is enough to read
// what a command changes, not a shell.
func shellWords(cmd string) []string {
	l := &lexer{cmd: cmd}
	for l.i = 0; l.i < len(cmd); l.i++ {
		switch c := cmd[l.i]; {
		case c == '\'' || c == '"':
			l.quoted(c)
		case c == '\\' && l.i+1 < len(cmd):
			l.word = true
			l.i++
			if cmd[l.i] != '\n' {
				l.b.WriteByte(cmd[l.i])
			}
		case c == ' ' || c == '\t':
			l.flush()
		case strings.IndexByte("\n;|&><", c) >= 0:
			l.operator(c)
		default:
			l.word = true
			l.b.WriteByte(c)
		}
	}
	l.flush()

	return l.out
}

// lexer is shellWords' state: the command, the place in it, the word so
// far, and the words.
type lexer struct {
	cmd  string
	i    int
	b    strings.Builder
	word bool
	out  []string
}

func (l *lexer) flush() {
	if l.word {
		l.out = append(l.out, l.b.String())
		l.b.Reset()
		l.word = false
	}
}

// quoted reads a quoted part of a word: in single quotes as it is, in
// double quotes with \", \\, \$ and \` unescaped.
func (l *lexer) quoted(q byte) {
	l.word = true
	for l.i++; l.i < len(l.cmd) && l.cmd[l.i] != q; l.i++ {
		if q == '"' && l.cmd[l.i] == '\\' && l.i+1 < len(l.cmd) && strings.IndexByte(`"\$`+"`", l.cmd[l.i+1]) >= 0 {
			l.i++
		}
		l.b.WriteByte(l.cmd[l.i])
	}
}

// operator reads an operator: one character, or two (&&, ||, >>, &>), a
// 1 or 2 before > as part of it, and the file descriptor after >&.
func (l *lexer) operator(c byte) {
	op := string(c)
	if c == '>' && l.word && (l.b.String() == "1" || l.b.String() == "2") {
		op = l.b.String() + op // 2> belongs to the redirection
		l.b.Reset()
		l.word = false
	}
	l.flush()
	if l.i+1 < len(l.cmd) && (l.cmd[l.i+1] == c && c != '\n' && c != ';' || c == '&' && l.cmd[l.i+1] == '>') {
		op += string(l.cmd[l.i+1])
		l.i++
	}
	l.out = append(l.out, op)
	if strings.HasSuffix(op, ">") && l.i+1 < len(l.cmd) && l.cmd[l.i+1] == '&' {
		j := l.i + 2 // >&1: a file descriptor, not a background command
		for j < len(l.cmd) && l.cmd[j] >= '0' && l.cmd[j] <= '9' {
			j++
		}
		l.out = append(l.out, l.cmd[l.i+1:j])
		l.i = j - 1
	}
}

// simpleCommands splits words at the operators that end a command, and
// opens sh -c and bash -c scripts, and the rtk and env wrappers, so each
// command starts with its program.
func simpleCommands(words []string) [][]string {
	var out [][]string
	var cur []string
	end := func() {
		if len(cur) > 0 {
			out = append(out, unwrap(cur)...)
		}
		cur = nil
	}
	for _, w := range words {
		switch w {
		case ";", "\n", "&&", "||", "|", "&":
			end()
		default:
			cur = append(cur, w)
		}
	}
	end()

	return out
}

// unwrap takes off the wrappers a command runs under: rtk (and rtk proxy),
// env with its assignments, sudo, command, time, and a shell's -c script,
// whose commands it returns.
func unwrap(cmd []string) [][]string {
	for len(cmd) > 0 {
		switch {
		case cmd[0] == "rtk" && len(cmd) > 1 && cmd[1] == "proxy":
			cmd = cmd[2:]
		case slices.Contains([]string{"rtk", "sudo", "command", "time", "env", "nohup"}, cmd[0]):
			cmd = cmd[1:]
		case strings.Contains(cmd[0], "=") && !strings.HasPrefix(cmd[0], "-"):
			cmd = cmd[1:] // VAR=value before the program
		case slices.Contains([]string{"sh", "bash", "zsh"}, path.Base(cmd[0])) && len(cmd) > 2 && cmd[1] == "-c":
			return simpleCommands(shellWords(cmd[2]))
		default:
			return [][]string{cmd}
		}
	}

	return nil
}

// ShellChanged are the files a shell command writes, moves, copies or
// removes as its text shows: redirections, tee, mv, cp, rm, touch, git mv
// and git rm, and sed -i. A script or program that writes files is not
// seen.
func ShellChanged(cmd string) []string {
	var out []string
	add := func(p string) {
		if p == "" || p == "-" || p == "/dev/null" || strings.HasPrefix(p, "&") || strings.ContainsAny(p, "$*?`") {
			return
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	for _, c := range simpleCommands(shellWords(cmd)) {
		changedBy(redirected(c, add), add)
	}
	for _, m := range pythonWrite.FindAllStringSubmatch(cmd, -1) {
		add(m[1] + m[2])
	}

	return out
}

// pythonWrite finds a file a Python one-liner writes: Path("x").write_text
// or write_bytes, and open("x", "w") or "a".
var pythonWrite = regexp.MustCompile(`Path\(\s*["']([^"']+)["']\s*\)\.write_(?:text|bytes)|open\(\s*["']([^"']+)["']\s*,\s*["'][wa]`)

// changedBy gives the files a command without its redirections changes to
// add.
func changedBy(args []string, add func(string)) {
	if len(args) == 0 {
		return
	}
	prog, rest := path.Base(args[0]), operands(args[1:])
	if prog == "git" && len(rest) > 0 && (rest[0] == "mv" || rest[0] == "rm") {
		prog, rest = rest[0], operands(rest[1:])
	}
	switch prog {
	case "mv", "cp":
		for _, p := range moved(rest, prog == "mv") {
			add(p)
		}
	case "rm", "touch", "tee":
		for _, p := range rest {
			add(p)
		}
	case "sed":
		if slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-i") }) && len(rest) > 1 {
			for _, p := range rest[1:] { // the first operand is the script
				add(p)
			}
		}
	}
}

// moved are the files mv or cp changes: each file it makes in the
// destination, and each source when it moves them (mv removes it; cp
// leaves its source as it was). The destination is a folder when it ends
// with a slash, when there are several sources, or when it has no
// extension and the source has one; then each file keeps its name in it.
func moved(operands []string, move bool) []string {
	if len(operands) < 2 {
		return nil
	}
	srcs, dst := operands[:len(operands)-1], operands[len(operands)-1]
	folder := strings.HasSuffix(dst, "/") || len(srcs) > 1 || path.Ext(dst) == "" && path.Ext(srcs[0]) != ""
	var out []string
	if move {
		out = slices.Clone(srcs)
	}
	for _, src := range srcs {
		if folder {
			out = append(out, path.Join(dst, path.Base(src)))
		} else {
			out = append(out, dst)
		}
	}

	return out
}

// redirected gives each file a command writes with > or >> to add, and
// returns the command without its redirections.
func redirected(cmd []string, add func(string)) []string {
	var args []string
	for i := 0; i < len(cmd); i++ {
		switch cmd[i] {
		case ">", ">>", "1>", "1>>", "&>", "&>>":
			if i+1 < len(cmd) {
				add(cmd[i+1])
				i++
			}
		case "2>", "2>>", "<":
			i++ // stderr's file, or an input
		default:
			args = append(args, cmd[i])
		}
	}

	return args
}

// operands are the arguments that are not options.
func operands(args []string) []string {
	var out []string
	for _, a := range args {
		if a != "" && (!strings.HasPrefix(a, "-") || a == "-") { // '' is sed -i's empty suffix
			out = append(out, a)
		}
	}

	return out
}

// searchMiss reports whether a failing command is a search that found
// nothing: rg, grep, find, test, diff and their kind exit 1 for that, which
// is no failure worth recalling.
func searchMiss(cmd string, exit int) bool {
	if exit != 1 {
		return false
	}
	cmds := simpleCommands(shellWords(cmd))
	if len(cmds) == 0 {
		return false
	}
	last := cmds[len(cmds)-1]
	if len(last) == 0 {
		return false
	}

	return slices.Contains([]string{"rg", "grep", "egrep", "fgrep", "find", "test", "[", "diff", "cmp", "ls", "fd", "which"}, path.Base(last[0]))
}
