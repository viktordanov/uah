package shellenv

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A fish snapshot lets each command skip fish's configuration. fish reads
// config.fish, conf.d and its plugins on every start, also for `fish -c`,
// which costs tens of milliseconds a command. A session instead runs its
// configured fish once, keeps what the configuration changed (variables,
// PATH, and functions it defined in place), and starts each command's fish
// with --no-config and that script (FishArgs), as Codex and Claude Code
// snapshot the user's shell. Only fish takes one: zsh and bash keep their
// startup as it is.

// IsFish reports whether shell is fish.
func IsFish(shell string) bool { return filepath.Base(shell) == "fish" }

// FishArgs are fish's arguments to start without its configuration and
// read the snapshot at path instead.
func FishArgs(path string) []string {
	return []string{"--no-config", "-C", "source " + fishQuote(path)}
}

// FishRun runs fish with args before `-c command`, as a session's
// commands run (its sandbox wrapper, environment, and directory), and
// returns what it printed.
type FishRun func(ctx context.Context, args []string, command string) (string, error)

// ErrFishSnapshot reports a snapshot that does not reproduce the
// configured fish: the session keeps reading the configuration.
var ErrFishSnapshot = errors.New("the fish snapshot does not match the configured shell")

// FishSnapshot runs fish without and with its configuration, writes what
// the configuration changed as a fish script (write returns its path),
// and checks that fish with that script instead of the configuration
// has the same variables, PATH and functions. It returns the script's path.
func FishSnapshot(ctx context.Context, run FishRun, write func(string) (string, error)) (string, error) {
	base, err := fishDump(ctx, run, []string{"--no-config"}, false)
	if err != nil {
		return "", err
	}
	// Only fish 4 was checked: its own functions are built in, and
	// --no-config leaves fish_function_path empty.
	if v := base.vars["version"].values; len(v) == 0 || !fishAtLeast4(v[0]) {
		return "", fmt.Errorf("%w: fish %s is older than 4", ErrFishSnapshot, strings.Join(v, ""))
	}
	conf, err := fishDump(ctx, run, nil, true)
	if err != nil {
		return "", err
	}
	if !conf.vars["PWD"].equal(base.vars["PWD"]) {
		return "", fmt.Errorf("%w: the configuration changes directory", ErrFishSnapshot)
	}
	script, err := fishScript(base, conf)
	if err != nil {
		return "", err
	}
	path, err := write(script)
	if err != nil {
		return "", err
	}
	got, err := fishDump(ctx, run, FishArgs(path), true)
	if err != nil {
		return "", err
	}
	if diff := conf.differs(got, path); diff != "" {
		return "", fmt.Errorf("%w: %s", ErrFishSnapshot, diff)
	}

	return path, nil
}

// fishDumpCommand prints every variable, with its flags and its values
// escaped for fish (PWD first, which set --names leaves out), then every
// event handler in the order fish runs them, then the resource limits,
// then every function that
// is loaded or fish's own: its name and, with details,
// where it came from and, unless fish loads it from a file named for it
// in fish_function_path or it is fish's own, its definition. It empties
// fish_function_path first, so listing and asking load none of the
// user's files, whose top-level code would run: fish then forgets the
// functions it loaded from them, which load again when called. The
// separators (ASCII 0x1c-0x1f) never occur in escaped values.
const fishDumpCommand = `printf 'g\x1fPWD\x1f%s\x1e' (string escape --style=script -- $PWD)
for __uah_n in (set --names)
    string match -q -- '__uah_*' $__uah_n; and continue
    contains -- $__uah_n history fish_killring; and continue
    set -l __uah_k g
    set -q -x $__uah_n; and set __uah_k x
    set -q --path $__uah_n; and set __uah_k $__uah_k"p"
    printf '%s\x1f%s' $__uah_k $__uah_n
    set -q $__uah_n[1]; and printf '\x1f%s' (string escape --style=script -- $$__uah_n)
    printf '\x1e'
end
printf '\x1d'
functions --handlers
printf '\x1d'
ulimit -a
ulimit -H -a
printf '\x1d'
set -l __uah_path $fish_function_path
set -g fish_function_path
for __uah_f in (functions --all --names)
    printf '%s' $__uah_f
    if set -q __uah_details
        set -l __uah_d (functions --details $__uah_f)
        printf '\x1f%s' $__uah_d
        if not string match -q -- 'embedded:functions/*' $__uah_d
            and not begin
                string match -q -- "*/$__uah_f.fish" $__uah_d
                and contains -- (string replace -r -- '/[^/]*$' '' $__uah_d) $__uah_path
            end
            printf '\x1f'
            functions $__uah_f
        end
    end
    printf '\x1e'
end
printf '\x1c'
`

// fishVar is one variable: exported, a path variable, and its values as
// fish escapes them.
type fishVar struct {
	exported, path bool
	values         []string
}

func (v fishVar) equal(u fishVar) bool {
	return v.exported == u.exported && v.path == u.path && slices.Equal(v.values, u.values)
}

// fishFunc is one function: the file it came from, and its definition
// when it was not loaded from a file named for it.
type fishFunc struct {
	details, body string
}

type fishState struct {
	vars  map[string]fishVar
	funcs map[string]fishFunc
	// handlers is what functions --handlers lists: each event's handlers,
	// in the order they run.
	handlers string
	// limits are the soft and hard resource limits (ulimit -a), which a
	// snapshot cannot set: one that differs keeps the configuration.
	limits string
}

const pathVar = "PATH"

// fishVolatile are variables fish sets for each process or that a script
// cannot set: a snapshot neither keeps nor compares them. PATH is kept
// apart (fishScript).
var fishVolatile = []string{
	pathVar, "PWD", "SHLVL", "_", "status", "pipestatus", "status_generation", "fish_pid", "last_pid",
	"history", "fish_history", "fish_private_mode", "hostname", "version", "FISH_VERSION",
	"CMD_DURATION", "fish_kill_signal", "fish_killring", "fish_bind_mode",
}

// fishWhere matches a status call that names the file of the code that
// runs it, which differs in the snapshot.
var fishWhere = regexp.MustCompile(`\bstatus\s+(-f|-d|--current-filename|--current-dirname|current-filename|current-dirname|filename|dirname)\b`)

// fishDump runs the dump under args, with where each function came from
// when details is set.
func fishDump(ctx context.Context, run FishRun, args []string, details bool) (fishState, error) {
	command := fishDumpCommand
	if details {
		command = "set -l __uah_details\n" + command
	}
	out, err := run(ctx, args, command)
	if err != nil {
		return fishState{}, err
	}
	state, ok := parseFishDump(out)
	if !ok {
		return fishState{}, fmt.Errorf("%w: unreadable output", ErrFishSnapshot)
	}

	return state, nil
}

func parseFishDump(out string) (fishState, bool) {
	body, _, complete := strings.Cut(out, "\x1c")
	vars, rest, ok := strings.Cut(body, "\x1d")
	handlers, rest, ok2 := strings.Cut(rest, "\x1d")
	limits, funcs, ok3 := strings.Cut(rest, "\x1d")
	if !complete || !ok || !ok2 || !ok3 {
		return fishState{}, false
	}
	state := fishState{vars: map[string]fishVar{}, funcs: map[string]fishFunc{}, handlers: handlers, limits: limits}
	for record := range strings.SplitSeq(vars, "\x1e") {
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x1f")
		if len(fields) < 2 || fields[1] == "" {
			return fishState{}, false
		}
		state.vars[fields[1]] = fishVar{
			exported: strings.Contains(fields[0], "x"), path: strings.Contains(fields[0], "p"),
			values: fields[2:],
		}
	}
	for record := range strings.SplitSeq(funcs, "\x1e") {
		if record == "" {
			continue
		}
		fields := strings.SplitN(record, "\x1f", 3)
		if fields[0] == "" {
			return fishState{}, false
		}
		var f fishFunc
		if len(fields) > 1 {
			f.details = fields[1]
		}
		if len(fields) > 2 {
			f.body = fields[2]
		}
		state.funcs[fields[0]] = f
	}

	return state, true
}

// fishScript writes what conf, fish with its configuration, has that
// base, fish without, lacks: the variables it set or changed, as globals
// (a universal one included: a command must not write fish's universal
// file), the ones it erased, the functions it defined in place, and PATH.
// PATH is the configured one after whatever the command's own PATH has
// that base's lacked, such as the tool bridge's directory on a run that
// opens it, so those stay first, as when the wrapper sets them before
// the configuration runs.
func fishScript(base, conf fishState) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by uah: what fish's configuration set up, read instead of it.\n")
	for _, name := range slices.Sorted(maps.Keys(conf.vars)) {
		v := conf.vars[name]
		if slices.Contains(fishVolatile, name) {
			continue
		}
		if old, ok := base.vars[name]; ok && old.equal(v) {
			continue
		}
		if !fishName(name) {
			return "", fmt.Errorf("%w: variable name %q", ErrFishSnapshot, name)
		}
		flags := "-g"
		if v.exported {
			flags += "x"
		}
		if v.path {
			flags += " --path"
		} else {
			flags += " --unpath"
		}
		fmt.Fprintf(&b, "set %s %s", flags, name)
		for _, value := range v.values {
			b.WriteString(" " + value)
		}
		b.WriteString("\n")
	}
	for _, name := range slices.Sorted(maps.Keys(base.vars)) {
		if _, ok := conf.vars[name]; !ok && !slices.Contains(fishVolatile, name) && fishName(name) {
			fmt.Fprintf(&b, "set -e %s\n", name)
		}
	}
	basePath, confPath := base.vars[pathVar], conf.vars[pathVar]
	b.WriteString("set -l __uah_path\nfor __uah_p in $PATH\n    contains -- $__uah_p " + strings.Join(basePath.values, " ") +
		"; or set -a __uah_path $__uah_p\nend\nset -gx PATH $__uah_path " + strings.Join(confPath.values, " ") + "\nset -e __uah_path __uah_p\n")
	handlers := conf.handlerNames()
	for _, name := range conf.functionOrder() {
		f := conf.funcs[name]
		if f.body == "" {
			if handlers[name] {
				// The configuration loaded it from its file, which defined
				// the handler: load it the same way, in its turn.
				fmt.Fprintf(&b, "functions -q -- %s\n", fishQuote(name))
			}

			continue // otherwise fish_function_path, or fish itself, loads it when called
		}
		if fishWhere.MatchString(f.body) {
			return "", fmt.Errorf("%w: function %s asks for its file", ErrFishSnapshot, name)
		}
		b.WriteString(f.body)
		if !strings.HasSuffix(f.body, "\n") {
			b.WriteString("\n")
		}
	}

	return b.String(), nil
}

// differs names what got, fish with the snapshot at snapshot, has other
// than s, fish with its configuration, or "" when nothing.
func (s fishState) differs(got fishState, snapshot string) string {
	for name, v := range s.vars {
		if slices.Contains(fishVolatile, name) && name != pathVar {
			continue
		}
		if u, ok := got.vars[name]; !ok || !u.equal(v) {
			return "variable " + name
		}
	}
	for name := range got.vars {
		if _, ok := s.vars[name]; !ok && !slices.Contains(fishVolatile, name) {
			return "variable " + name
		}
	}
	if got.handlers != s.handlers {
		return "event handlers"
	}
	if got.limits != s.limits {
		return "resource limits"
	}
	// A function the snapshot defines comes from it; any other, such as
	// one the configuration did not change, from where it came before, if
	// it is loaded yet: one a file defines beside the function it is named
	// for loads with that function. A function file the configuration
	// loaded loads again when a command calls it, and runs its top-level
	// code again; fish cannot list which it loaded without loading the
	// others.
	for name, f := range s.funcs {
		g, ok := got.funcs[name]
		if !ok && f.body == "" {
			continue // fish loads it when it is called, as with the configuration
		}
		if !ok || (f.body != "" && g.details != snapshot) || (f.body == "" && g.details != f.details) {
			return fmt.Sprintf("function %s from %s, not %s", name, g.details, f.details)
		}
	}

	return ""
}

// functionOrder is the order the snapshot defines the functions in:
// event handlers as fish runs them, since fish runs one event's handlers
// in the order they were defined, then the others by name. A handler
// fish loaded from its file is in it though the dump left it out.
func (s fishState) functionOrder() []string {
	var order []string
	seen := map[string]bool{}
	for line := range strings.Lines(s.handlers) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] == "Event" {
			continue
		}
		if name := fields[len(fields)-1]; !seen[name] {
			seen[name] = true
			order = append(order, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.funcs)) {
		if !seen[name] {
			order = append(order, name)
		}
	}

	return order
}

// handlerNames are the functions that handle an event.
func (s fishState) handlerNames() map[string]bool {
	names := map[string]bool{}
	for line := range strings.Lines(s.handlers) {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] != "Event" {
			names[fields[len(fields)-1]] = true
		}
	}

	return names
}

// fishAtLeast4 reports whether version is fish 4 or later.
func fishAtLeast4(version string) bool {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)

	return err == nil && n >= 4
}

// fishName reports whether name is a variable name fish accepts, so it
// can go into the script unquoted.
func fishName(name string) bool {
	for _, r := range name {
		if r != '_' && (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}

	return name != ""
}

// fishQuote quotes s for fish.
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}
