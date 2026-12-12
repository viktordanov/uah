package main

import (
	"strings"
	"unicode/utf8"
)

// Match whole declaration lines, skipping nested Rust comments and the
// interiors of multiline strings. A malformed or reformatted declaration
// needs human review. This is a selector, not a Rust parser.
func (a asset) declarations(data []byte) map[string]int {
	before, after, _ := strings.Cut(a.Selector, `"`+a.UpstreamName+`"`)
	names := map[string]int{}
	var scan rustLines
	for line := range strings.SplitSeq(string(data), "\n") {
		tail, ok := strings.CutPrefix(strings.TrimSpace(scan.code(line)), before+`"`)
		if !ok {
			continue
		}
		if name, ok := strings.CutSuffix(tail, `"`+after); ok && identifier.MatchString(name) {
			names[name]++
		}
	}

	return names
}

type rustLines struct {
	depth int
	quote string
	raw   bool
}

func (s *rustLines) code(line string) string {
	var out strings.Builder
	for i := 0; i < len(line); {
		rest := line[i:]
		switch {
		case s.depth > 0:
			i += s.comment(rest)
		case s.quote != "":
			// A continuation that looks exactly like a declaration is data.
			i += s.literal(rest)
		case strings.HasPrefix(rest, "//"):
			return out.String()
		case strings.HasPrefix(rest, "/*"):
			out.WriteByte(' ')
			s.depth++
			i += 2
		default:
			n := s.token(rest)
			out.WriteString(rest[:n])
			i += n
		}
	}

	return out.String()
}

func (s *rustLines) comment(text string) int {
	switch {
	case strings.HasPrefix(text, "/*"):
		s.depth++
	case strings.HasPrefix(text, "*/"):
		s.depth--
	default:
		return 1
	}

	return 2
}

// Distinguish a character literal such as '"' from a lifetime such as 'a.
// Strings can contain either comment delimiter. An r prefix adds a raw
// string whose closing delimiter has the same number of hashes.
func (s *rustLines) token(text string) int {
	switch text[0] {
	case '\'':
		if len(text) < 3 {
			return 1
		}
		_, n := utf8.DecodeRuneInString(text[1:])
		if text[1] == '\\' {
			n++
		}
		if 1+n < len(text) && text[1+n] == '\'' {
			return n + 2
		}
	case '"':
		s.quote, s.raw = `"`, false
		return 1 + s.literal(text[1:])
	case 'r':
		n := 1
		for n < len(text) && text[n] == '#' {
			n++
		}
		if n < len(text) && text[n] == '"' {
			s.quote, s.raw = `"`+text[1:n], true
			return n + 1 + s.literal(text[n+1:])
		}
	}

	return 1
}

func (s *rustLines) literal(text string) int {
	for i := 0; i < len(text); i++ {
		if !s.raw && text[i] == '\\' {
			i++
			continue
		}
		if strings.HasPrefix(text[i:], s.quote) {
			n := i + len(s.quote)
			s.quote = ""
			return n
		}
	}

	return len(text)
}
