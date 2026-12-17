package embedded

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
)

// requestWords reads only this submission, without developer instructions
// or text a resource server attached to it. Try exact configured names
// before treating punctuation inside a name as a word boundary.
func requestWords(req core.Request, servers []string) [][]string {
	if len(req.Messages) == 0 {
		return [][]string{submissionWords(req.Prompt, servers)}
	}
	var groups [][]string
	for _, msg := range req.Messages {
		if msg.Role != core.RoleDeveloper && !session.IsReportID(msg.ID) {
			groups = append(groups, submissionWords(session.TaskText(msg.ID, msg.Text), servers))
		}
	}

	return groups
}

func submissionWords(text string, servers []string) []string {
	var words []string
	for rest := mcp.SubmissionText(text); rest != ""; {
		if name := requestServer(rest, servers); name != "" {
			words = append(words, name)
			rest = rest[len(name):]
			if name[0] == '@' && strings.HasPrefix(rest, ":") {
				rest = afterResource(rest)
			}

			continue
		}
		end := strings.IndexFunc(rest, requestBoundary)
		if end < 0 {
			end = len(rest)
		}
		if end == 0 {
			_, n := utf8.DecodeRuneInString(rest)
			rest = rest[n:]

			continue
		}
		if word := requestWord(rest[:end], servers); word != "" {
			words = append(words, word)
		}
		rest = rest[end:]
	}

	return words
}

func afterResource(s string) string {
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[i:]
	}
	return ""
}

func requestBoundary(c rune) bool {
	return unicode.IsSpace(c) || c >= utf8.RuneSelf && unicode.IsPunct(c) || strings.ContainsRune("`\"'()[]{}<>,;!?=*~", c)
}

// Prefer the longest complete name. A configured "team=docs" must
// win over "team", including when used as a resource mention.
func requestServer(text string, servers []string) string {
	best := ""
	for _, name := range servers {
		if name == "" {
			continue
		}
		if strings.HasPrefix(text, "@") && !strings.HasPrefix(name, "@") {
			name = "@" + name
		}
		rest, ok := strings.CutPrefix(text, name)
		if !ok || len(name) <= len(best) {
			continue
		}
		tail := strings.TrimLeft(rest, ".:")
		after, _ := utf8.DecodeRuneInString(tail)
		if tail == "" || requestBoundary(after) || strings.HasPrefix(rest, ":") && text[0] == '@' {
			best = name
		}
	}

	return best
}

func requestWord(word string, servers []string) string {
	word = trimRequestWord(word, servers)
	if strings.HasPrefix(word, "@") {
		if mentions := mcp.Mentions(word, servers); len(mentions) != 0 {
			return "@" + mentions[0].Server
		}
	}

	return word
}

// Strip sentence punctuation and paired Markdown emphasis, without
// changing underscores or punctuation that belong to a configured name.
func trimRequestWord(word string, servers []string) string {
	for word != "" {
		if slices.Contains(servers, word) || strings.HasPrefix(word, "@") && slices.Contains(servers, word[1:]) {
			return word
		}
		if strings.HasSuffix(word, ".") || strings.HasSuffix(word, ":") {
			word = word[:len(word)-1]

			continue
		}
		if len(word) < 3 || !strings.ContainsAny(word[:1], "*_~") || word[0] != word[len(word)-1] {
			break
		}
		word = word[1 : len(word)-1]
	}

	return word
}

// requested recognizes qualified tool and server names, @mentions and
// "use <server>" or "<server> MCP" in a prompt. An unrelated substring
// of a longer name never waits for a different server.
func (s mcpSelection) requested(server string, groups [][]string) bool {
	// "use" in one message cannot qualify a name in another.
	return slices.ContainsFunc(groups, func(words []string) bool {
		return s.requestedIn(server, words)
	})
}

func (s mcpSelection) requestedIn(server string, words []string) bool {
	name := mcp.Prefix + mcp.Sanitize(server)
	for i, word := range words {
		switch {
		case word == name || word == name+"__" || word == "@"+server:
			return true
		case word == server && namesServer(words, i):
			return true
		case strings.HasPrefix(word, mcp.Prefix) && s.requestedTool(server, name+"__", word):
			return true
		}
	}

	return false
}

func namesServer(words []string, i int) bool {
	label := func(word string) bool { return strings.EqualFold(word, "server") || strings.EqualFold(word, "mcp") }

	return len(words) == 1 || i > 0 && (strings.EqualFold(words[i-1], "use") || label(words[i-1])) ||
		i+1 < len(words) && label(words[i+1])
}
