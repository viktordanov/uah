package instructions

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// TaskPaths extracts explicit path mentions only. No directory search or
// shell interpretation: an unquoted word must include a slash or start
// with @. Quoted paths can have spaces. A source location's line and
// column suffix does not belong to the path.
func TaskPaths(text string) []string {
	const maxPaths = 32
	var paths []string
	if !strings.ContainsAny(text, "/@") {
		return nil
	}
	// Stop scanning after the first distinct targets. A long pasted log
	// should neither allocate a slice of every word nor fill the limit
	// with repeated mentions of the same path.
	seen := make(map[string]bool)
	for text != "" {
		at := pathWord.FindStringIndex(text)
		if at == nil {
			break
		}
		word := text[at[0]:at[1]]
		literal := strings.ContainsRune("\"'`", rune(word[0]))
		text = text[at[1]:]
		word = strings.TrimLeft(word, ",;:{}<>\"'`!?")
		// Keep a final traversal component through punctuation cleanup.
		// Otherwise "api/.." would select api rather than being rejected.
		clean := strings.TrimRight(word, ".,;:{}<>\"'`!?")
		if strings.HasSuffix(clean, "/") && strings.HasPrefix(word[len(clean):], "..") {
			continue
		}
		word = linkText(clean)
		if !literal {
			word = linkText(unemphasize(word))
		}
		p, mention := strings.CutPrefix(word, "@")
		if p == "" || (!mention && !strings.ContainsRune(p, '/')) ||
			strings.Contains(p, "://") || strings.ContainsAny(p, "$~*?\\") {
			continue
		}
		p = locationSuffix.ReplaceAllString(p, "")
		// A protected directory above the workspace is not an
		// instruction source. Scope checks absolute paths relative
		// to its root. Reject traversal before filepath.Rel cleans it.
		p = pathPrefix(p, !filepath.IsAbs(p))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
		if len(paths) == maxPaths {
			break
		}
	}

	return paths
}

// Unwrap paired Markdown emphasis around a path. Keep wildcards in
// the path and whole wildcard components so a glob such as **/api/** fails
// the wildcard check. Quoted and code spans keep literal underscores.
func unemphasize(word string) string {
	if len(word) < 3 || (word[0] != '*' && word[0] != '_') {
		return word
	}
	mark := word[0]
	n := 0
	for n < 3 && n < len(word) && word[n] == mark {
		n++
	}
	if len(word) <= 2*n || !strings.HasSuffix(word, word[:n]) {
		return word
	}
	inner := word[n : len(word)-n]
	if mark == '*' && (strings.HasPrefix(inner, "/") && strings.HasSuffix(inner, "/") || strings.ContainsRune(inner, '*')) {
		return word
	}

	return inner
}

// Strip the outer brackets of a link label, keeping route segments
// such as [locale]/users/[id] intact.
func linkText(word string) string {
	if !strings.HasPrefix(word, "[") || !strings.HasSuffix(word, "]") {
		return word
	}
	depth := 0
	for i, c := range word {
		switch c {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 && i < len(word)-1 {
				return word
			}
		}
	}
	if depth == 0 {
		return word[1 : len(word)-1]
	}

	return word
}

var (
	// The unquoted alternative consumes an apostrophe inside a word.
	// Only a quote at a word boundary can delimit a path with spaces.
	// Parenthesized route groups end with a slash, unlike a link.
	pathWord       = regexp.MustCompile("`[^`\\n]+`|\"[^\"\\n]+\"|'[^'\\n]+'|(?:[^\\s`\"<>(),;]|\\([^()\\s]+\\)/)+")
	locationSuffix = regexp.MustCompile(`(:[[:digit:]]+){1,2}$|#L[[:digit:]]+(-L?[[:digit:]]+)?$`)
)

const maxPathBytes = 4096

// allowedPath rejects traversal and protected directories before any
// filesystem lookup. The Root used by Scope also confines symlinks.
func allowedPath(p string) bool {
	return p != "" && eligiblePrefix(p) == p
}

// A protected child still inherits the ordinary rules of its parents.
// Reject traversal anywhere, even in a suffix we will never inspect.
func eligiblePrefix(p string) string { return pathPrefix(p, true) }

func pathPrefix(p string, checkProtected bool) string {
	if len(p) > maxPathBytes || strings.ContainsFunc(p, unicode.IsControl) {
		return ""
	}
	prefix := p
	offset := 0
	for name := range strings.SplitSeq(filepath.ToSlash(p), "/") {
		if name == ".." {
			return ""
		}
		if checkProtected && protectedDirectory(name) && offset < len(prefix) {
			prefix = p[:max(0, offset-1)]
		}
		offset += len(name) + 1
	}

	return prefix
}

func protectedDirectory(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".uah", ".uagent", ".codex", ".agents", ".claude", ".ssh", ".aws":
		return true
	}

	return false
}
