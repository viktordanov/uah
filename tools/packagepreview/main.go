// Command packagepreview prepares local release notes and package files
// from an existing tag. It has no publication or installation mode.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type options struct {
	repo, version, assets, formula, pkgbuild, output string
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "packagepreview:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, diag io.Writer) error {
	var o options
	fs := flag.NewFlagSet("packagepreview", flag.ContinueOnError)
	fs.SetOutput(diag)
	fs.StringVar(&o.repo, "repo", ".", "uah checkout with the release tags")
	fs.StringVar(&o.version, "version", "", "published version without v, e.g. 1.21.0")
	fs.StringVar(&o.assets, "assets", "", "local directory with exactly four archives and their SHA-256 files")
	fs.StringVar(&o.formula, "formula", "", "local Homebrew Formula/uah.rb")
	fs.StringVar(&o.pkgbuild, "pkgbuild", "", "local AUR PKGBUILD")
	fs.StringVar(&o.output, "out", "", "new preview directory under an existing scratch directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}

		return err
	}
	if fs.NArg() != 0 || !stable("v"+o.version) || o.assets == "" || o.formula == "" || o.pkgbuild == "" || o.output == "" || o.repo == "" {
		return errors.New("expected -version MAJOR.MINOR.PATCH -assets DIR -formula FILE -pkgbuild FILE -out NEW_DIR [-repo DIR]")
	}
	dest, err := resolvedOutput(o.output)
	if err != nil {
		return err
	}
	o.output = dest
	if err := newDestination(o.output); err != nil {
		return err
	}
	r, err := readRelease(ctx, o.repo, "v"+o.version)
	if err != nil {
		return err
	}
	if err := prepare(ctx, o, r); err != nil {
		return err
	}
	fmt.Fprintf(out, "Verified four %s archives. Draft for %s...%s in %s\n", r.tag, r.previous, r.tag, o.output)

	return nil
}

// Resolve the existing paths before filepath.Join or Dir can discard a
// symlink followed by "..". Keep the new directory's final name literal.
func resolvedOutput(path string) (string, error) {
	parent, name := filepath.Split(strings.TrimRight(path, string(filepath.Separator)))
	if name == "" || name == "." || name == ".." {
		return "", errors.New("expected a new directory name")
	}
	if parent == "" {
		parent = "."
	}
	dir, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, name), nil
}

func prepare(ctx context.Context, o options, r release) error {
	var err error
	o.assets, err = filepath.EvalSymlinks(o.assets)
	if err != nil {
		return err
	}
	o.output, err = resolvedOutput(o.output)
	if err != nil {
		return err
	}
	// A preview inside the asset directory would change the next run's inputs.
	assets, err := os.Stat(o.assets)
	if err != nil {
		return err
	}
	parent, err := os.Stat(filepath.Dir(o.output))
	if err != nil {
		return err
	}
	if os.SameFile(assets, parent) {
		return errors.New("choose a preview directory outside the release assets")
	}
	hashes, err := verifyAssets(o.assets, r)
	if err != nil {
		return err
	}
	formula, err := regularFile(o.formula, 1<<20)
	if err != nil {
		return err
	}
	pkg, err := regularFile(o.pkgbuild, 1<<20)
	if err != nil {
		return err
	}
	updated, err := homebrew(string(formula), r.tag, hashes)
	if err != nil {
		return fmt.Errorf("check Formula/uah.rb: %w", err)
	}
	arch, err := archLinux(string(pkg), r.tag, hashes)
	if err != nil {
		return fmt.Errorf("check PKGBUILD: %w", err)
	}

	return writePreview(ctx, o.output, string(formula), updated, arch, r.notes)
}

func newDestination(dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("preview destination already exists: %s", dir)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

// writePreview uses temporary a/ and b/ roots for a reproducible Git
// patch. Only b/ becomes the preview, after all checks and writes succeed.
func writePreview(ctx context.Context, dir, before, after, pkg, notes string) error {
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".uah-packagepreview-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	const oldPath, newPath = "a/Formula/uah.rb", "b/Formula/uah.rb"
	for _, path := range []string{oldPath, newPath} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(stage, path)), 0o700); err != nil {
			return err
		}
	}
	write := func(path, text string) error {
		return os.WriteFile(filepath.Join(stage, path), []byte(text), 0o600)
	}
	if err := write(oldPath, before); err != nil {
		return err
	}
	if err := write(newPath, after); err != nil {
		return err
	}
	patch, err := git(ctx, stage, "diff", "--no-index", "--no-prefix", "--no-color", "--no-ext-diff", "--no-textconv", "--abbrev=7", "--unified=3", "--", oldPath, newPath)
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1 || len(patch) == 0) {
		return fmt.Errorf("prepare formula patch: %w", err)
	}
	for name, text := range map[string]string{"notes.md": notes, "uah.rb.diff": string(patch), "PKGBUILD": pkg} {
		if err := write(filepath.Join("b", name), text); err != nil {
			return err
		}
	}
	if err := newDestination(dir); err != nil {
		return err
	}

	return os.Rename(filepath.Join(stage, "b"), dir)
}
