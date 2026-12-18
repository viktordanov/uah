package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// Shell returns a shell for the runner that runs every command under the
// policy and with the environment policy: a small script in dir that execs
// the sandbox around realShell, so `<script> -c <command>` is
// `<sandbox> <realShell> -c <command>`. Scripts are named by their content,
// so a session reuses one and a changed policy gets a new one. Shell creates
// the policy's TempDir (mode 0700) and sets TMPDIR, TMP, TEMP, and zsh's
// TMPPREFIX into it. With FullAccess, the default environment policy, and
// no TempDir it returns realShell.
//
// The scripts run outside the sandbox, so a sandboxed command must not
// change them: Shell makes dir a private directory (0700, the user's own),
// resolves its symlinks, so the path it returns has none that a command
// could swap, and adds it to the policy's ReadOnly paths, so it stays
// read-only also when it lies in a writable root, such as $TMPDIR. A
// script already in dir is used only when it is the user's, private, and
// has the content Shell would write; any other file is replaced.
func Shell(dir string, p Policy, env EnvPolicy, realShell string) (string, error) {
	return ShellCommand(dir, p, env, []string{realShell})
}

// ShellCommand is Shell for a shell with arguments before the runner's,
// such as fish reading a snapshot instead of its configuration: the
// script runs `<sandbox> <argv...> -c <command>`. It always writes a
// script when argv has arguments.
func ShellCommand(dir string, p Policy, env EnvPolicy, argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("no shell to run")
	}
	realShell := argv[0]
	dir, err := privateDir(dir)
	if err != nil {
		return "", err
	}
	// The scripts hold SetEnv's variables, such as a session's bridge
	// token, which no other session's command may read: hidden from every
	// command under bwrap, whatever its own policy sets.
	p.ReadOnly = append(slices.Clip(p.ReadOnly), dir)
	p.Hidden = append(slices.Clip(p.Hidden), dir)
	if p.TempDir != "" {
		// The sandbox can only grant a directory that exists: Seatbelt
		// matches resolved paths and bwrap binds existing ones.
		if err := os.MkdirAll(p.TempDir, 0o700); err != nil {
			return "", fmt.Errorf("failed to create the temporary directory: %w", err)
		}
	}
	argv = slices.Clone(argv)
	if p.Mode != FullAccess {
		if argv, err = p.Wrap(argv); err != nil {
			return "", err
		}
	} else if env.isDefault() && p.TempDir == "" && p.BinDir == "" && len(p.SetEnv) == 0 && len(argv) == 1 {
		return realShell, nil
	}

	return writeScript(dir, "sh-", script(p, env, argv))
}

// WriteTrusted writes content into the private directory dir, named by
// prefix and its content, as Shell writes its scripts, and returns its
// path: a file already there is kept only when it is a regular file of
// the user's, mode 0700, with exactly this content and one link.
func WriteTrusted(dir, prefix, content string) (string, error) {
	dir, err := privateDir(dir)
	if err != nil {
		return "", err
	}

	return writeScript(dir, prefix, content)
}

// script is the text of the script that runs argv with the policy's
// variables.
func script(p Policy, env EnvPolicy, argv []string) string {
	var vars [][2]string
	if p.TempDir != "" {
		for _, name := range tempVars {
			value := p.TempDir
			if name == "TMPPREFIX" {
				value = filepath.Join(p.TempDir, "zsh")
			}
			vars = append(vars, [2]string{name, value})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.SetEnv)) {
		vars = append(vars, [2]string{name, p.SetEnv[name]})
	}
	// The default environment policy keeps the inherited variables, so the
	// script exports its own and execs the sandbox directly, without a
	// process for env: only names the shell treats as plain variables.
	exports := env.isDefault() && !slices.ContainsFunc(vars, func(v [2]string) bool { return !exportable(v[0]) })
	var b strings.Builder
	b.WriteString("#!/bin/sh\n" + scriptHeader + string(p.Mode) + " sandbox.\n")
	if p.BinDir != "" { // read when the command runs, also by the env words below
		b.WriteString("PATH=" + quote(p.BinDir) + "${PATH:+:\"$PATH\"}\nexport PATH\n")
	}
	words := make([]string, 0, len(argv)+len(vars)+8)
	switch {
	case !env.isDefault():
		words = append(words, envWords(env, p.TempDir != "", p.BinDir)...)
	case !exports && len(vars) > 0:
		words = append(words, "/usr/bin/env")
	}
	for _, v := range vars {
		if exports {
			b.WriteString("export " + v[0] + "=" + quote(v[1]) + "\n")
		} else {
			words = append(words, quote(v[0]+"="+v[1]))
		}
	}
	for _, a := range argv {
		words = append(words, quote(a))
	}
	b.WriteString("exec " + strings.Join(words, " ") + " \"$@\"\n")

	return b.String()
}

// scriptHeader starts the second line of every script Shell writes, before
// the policy's mode.
const scriptHeader = "# Written by uah: runs the command in the "

// ScriptMode reads the sandbox mode from the header of a script Shell
// wrote, also of one an older policy named, which the current policy no
// longer returns. ok is false for any other file, such as a real shell, or
// a script that is gone.
func ScriptMode(path string) (mode Mode, ok bool) {
	if !strings.HasPrefix(filepath.Base(path), "sh-") {
		return "", false
	}
	// The path comes from a session file: only a regular file is read, and
	// the open does not block, as a FIFO's would.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	head := make([]byte, 128)
	n, _ := io.ReadFull(f, head)
	_, line, _ := strings.Cut(string(head[:n]), "\n")
	rest, found := strings.CutPrefix(line, scriptHeader)
	name, _, closed := strings.Cut(rest, " sandbox.\n")
	if !found || !closed || !slices.Contains(Modes, Mode(name)) {
		return "", false
	}

	return Mode(name), true
}

// exportable reports whether the script can export the variable itself:
// a temporary directory's or uah's own (UAH_*). Another name, even a valid
// one, can be special or read-only to the shell, such as UID; env sets it.
func exportable(name string) bool {
	return slices.Contains(tempVars, name) || strings.HasPrefix(name, "UAH_") && shellName(name)
}

// tempVars name the temporary directory; Shell sets each to the policy's
// TempDir. zsh ignores TMPDIR and makes its temporary files, such as a
// heredoc's, at $TMPPREFIX (default /tmp/zsh), so that is <TempDir>/zsh.
var tempVars = []string{"TMPDIR", "TMP", "TEMP", "TMPPREFIX"}

// writeScript writes an executable script into dir, named by prefix and
// its content (sh-<hash> for a shell), and returns its path. A file already there is kept only when
// it is a regular file of the user's, mode 0700, with exactly this content;
// anything else, such as a script a command replaced or a symlink, is
// replaced by a fresh copy.
func writeScript(dir, prefix, script string) (string, error) {
	sum := sha256.Sum256([]byte(script))
	path := filepath.Join(dir, prefix+hex.EncodeToString(sum[:8]))
	if trusted(path, script) {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, "."+prefix+"*")
	if err != nil {
		return "", fmt.Errorf("failed to write the sandbox shell: %w", err)
	}
	_, werr := tmp.WriteString(script)
	if err := errors.Join(werr, tmp.Chmod(0o700), tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())

		return "", fmt.Errorf("failed to write the sandbox shell: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())

		return "", fmt.Errorf("failed to save the sandbox shell: %w", err)
	}

	return path, nil
}

// trusted reports whether path is a script Shell wrote with this content:
// a regular file (not a symlink) owned by the user, mode 0700, with no
// other hard link through which it could change.
func trusted(path, script string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o700 || !ownedByUser(info) {
		return false
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
		return false
	}
	data, err := os.ReadFile(path)

	return err == nil && string(data) == script
}

// privateDir creates dir (mode 0700) when it is missing, makes sure it is a
// directory of the user's that no one else can write, and returns it
// absolute with its symlinks resolved.
func privateDir(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create %s: %w", dir, err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		resolved, err = filepath.Abs(resolved)
	}
	if err != nil {
		return "", fmt.Errorf("failed to resolve %s: %w", dir, err)
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", fmt.Errorf("failed to check %s: %w", dir, err)
	}
	if !info.IsDir() || !ownedByUser(info) {
		return "", fmt.Errorf("the sandbox shell directory %s is not a directory of the current user", dir)
	}
	if info.Mode().Perm() != 0o700 {
		if err := os.Chmod(resolved, 0o700); err != nil {
			return "", fmt.Errorf("failed to make %s private: %w", dir, err)
		}
	}

	return resolved, nil
}

// ownedByUser reports whether the file belongs to the current user.
func ownedByUser(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(st.Uid) == os.Getuid()
}

// Quote quotes s for /bin/sh.
func Quote(s string) string { return quote(s) }

// envWords starts the command with `env -i` and the variables the policy
// keeps. Inherited variables are copied from the environment when the
// command runs ("NAME=$NAME"), so no inherited value is written to disk;
// only the policy's own Set values are. With temp, tempVars are left out,
// for Shell to set.
func envWords(env EnvPolicy, temp bool, bin string) []string {
	words := []string{"/usr/bin/env", "-i"}
	for _, kv := range env.Apply(os.Environ()) {
		name, value, _ := strings.Cut(kv, "=")
		if !shellName(name) || temp && slices.Contains(tempVars, name) {
			continue
		}
		if v, ok := env.Set[name]; ok && v == value {
			if name == "PATH" && bin != "" { // the export above names $PATH, not this
				value = bin + ":" + value
			}
			words = append(words, quote(name+"="+value))
		} else {
			words = append(words, name+`="$`+name+`"`)
		}
	}

	return words
}

// shellName reports whether s can be referenced as $s.
func shellName(s string) bool {
	for i, r := range s {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}

	return s != ""
}

// quote quotes s for /bin/sh.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
