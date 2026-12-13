package bubble

import (
	"context"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// maxFiles bounds the "@" file list in very large workspaces.
const maxFiles = 20000

// workspaceFiles lists the workspace's files for "@" mentions: git's tracked
// and untracked-but-not-ignored files in a repository, else a walk that skips
// hidden directories.
func workspaceFiles(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err == nil {
		// Git's line format quotes non-ASCII names and escapes quotes.
		// Preserve the exact bytes, including any leading spaces.
		files := []string{}
		for name := range strings.SplitSeq(string(out), "\x00") {
			if menuFilename(name) {
				files = append(files, name)
				if len(files) == maxFiles {
					break
				}
			}
		}

		return files
	}
	files := []string{}
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || len(files) >= maxFiles || ctx.Err() != nil {
			return filepath.SkipAll
		}
		if d.IsDir() && path != dir && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			if rel, err := filepath.Rel(dir, path); err == nil && menuFilename(rel) {
				files = append(files, rel)
			}
		}

		return nil
	})

	return files
}

// A menu entry must fit on one terminal line and survive a UTF-8 draft.
func menuFilename(name string) bool {
	return name != "" && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
}
