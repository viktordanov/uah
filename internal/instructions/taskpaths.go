package instructions

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FileMention formats one file chosen in the composer. Simple names
// stay readable. Use an explicit quoted mention when punctuation could
// split the path or change its interpretation. Only that form decodes
// escapes, so ordinary quoted paths keep literal backslashes.
func FileMention(path string) string {
	if strings.HasSuffix(path, ".") || strings.HasPrefix(path, "_") && strings.HasSuffix(path, "_") || strings.ContainsFunc(path, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("/._-", r)
	}) {
		// A picked file must not ask for a skill or an MCP resource.
		quoted := strings.ReplaceAll(strconv.Quote(path), "$", `\u0024`)
		quoted = strings.ReplaceAll(quoted, "@", `\u0040`)

		return "@" + quoted
	}

	return path
}

// TaskPaths extracts explicit path mentions only. No directory search or
// shell interpretation: an unquoted word must include a slash or start
// with @. Quoted paths can have spaces. A source location's line and
// column suffix is stripped from unquoted paths.
func TaskPaths(text string) []string {
	const maxPaths = 32
	var paths []string
	if !strings.ContainsAny(text, "/@\"'`") {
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
		p := taskWord(text[at[0]:at[1]])
		text = text[at[1]:]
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

// Quoted paths are literal. A trailing exclamation point, a line-like
// suffix or square brackets can distinguish two different directories.
func taskWord(word string) string {
	if strings.HasPrefix(word, "@\"") {
		path, err := strconv.Unquote(word[1:])
		if err != nil {
			return ""
		}

		return path
	}
	last := len(word) - 1
	quoted := last > 0 && strings.ContainsRune("\"'`", rune(word[0])) && word[last] == word[0]
	if quoted {
		word = word[1:last]
	} else {
		word = strings.TrimLeft(word, ",;:{}<>\"'`!")
		// Do not turn a final traversal component into its parent.
		clean := strings.TrimRight(word, ".,;:{}<>\"'`!?")
		if strings.HasSuffix(clean, "/") && strings.HasPrefix(word[len(clean):], "..") {
			return ""
		}
		path := linkText(unemphasize(linkText(clean)))
		// A question mark touching an unquoted filename can be a
		// wildcard, even just before other punctuation. Only a closing
		// Markdown delimiter separates it unambiguously from the path.
		if n := strings.Count(word, "?"); n > 1 || n == 1 && (path == clean || strings.ContainsRune(path, '?')) {
			return ""
		}
		word = locationSuffix.ReplaceAllString(path, "")
	}
	// Quoted paths are local names. For example, fixtures/http://x
	// can name a directory under fixtures/http: on Unix. The normal
	// traversal, protected-name and workspace checks still apply.
	if quoted {
		return word
	}
	if strings.Contains(word, "://") || strings.ContainsAny(word, "$~*\\") {
		return ""
	}
	path, mention := strings.CutPrefix(word, "@")
	if !mention && !strings.ContainsRune(path, '/') {
		return ""
	}

	return path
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

// Match unicode.IsSpace in an unquoted word. POSIX space covers
// ASCII, U+0085 is NEL, and category Z includes all other separators.
const pathSpace = `[:space:]\x{85}\p{Z}`

// A slash or @ can introduce a route group even at the end of a
// path. A leading group needs a slash after it. Neither form joins
// a Markdown label to the parenthesized destination that follows it.
const routeGroup = "\\([^()/" + pathSpace + "`\"<>,;]+\\)"

// Consume an unquoted URL before splitting ordinary path lists.
// Commas, semicolons and parentheses can all belong to the URL.
const urlWord = "[^" + pathSpace + "`\"<>(),;]+://[^" + pathSpace + "`\"<>]*"

var (
	// The unquoted alternative consumes an apostrophe inside a word.
	// Only a quote at a word boundary can delimit a path with spaces.
	pathWord = regexp.MustCompile(`@"(?:[^"\\\n]|\\.)+"|` + "`[^`\\n]+`|\"[^\"\\n]+\"|'[^'\\n]+'|" + urlWord + "|(?:" +
		"[/@]" + routeGroup + "|" + routeGroup + "/(?:" + routeGroup + ")?|[^" + pathSpace + "`\"<>(),;])+")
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
	// Quoted byte escapes can produce invalid UTF-8 even when the
	// submitted text is valid. Paths become part of the model input.
	if len(p) > maxPathBytes || !utf8.ValidString(p) || strings.ContainsFunc(p, unicode.IsControl) {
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
