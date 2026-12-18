package mcp

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/viktordanov/uah/internal/images"
)

// "@server:uri" in a message names an MCP resource, as in Claude Code: the
// composer offers the resources after "@" beside the files, and on send
// each named resource is read and added to the message. Codex has no
// resource mentions.

// Mention is one "@server:uri" in a message.
type Mention struct {
	Server, URI string
}

// mentionTrim is what can end a sentence after a mention without being
// part of the URI.
const mentionTrim = ".,;:!?)]}'\""

// Mentions finds the resources a message names, once each, in order:
// "@server:uri" words whose server is one of servers.
func Mentions(text string, servers []string) []Mention {
	var out []Mention
	for word := range strings.FieldsSeq(text) {
		m := resourceMention(word, servers)
		if m.URI == "" {
			continue
		}
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}

	return out
}

func resourceMention(word string, servers []string) Mention {
	rest, ok := strings.CutPrefix(word, "@")
	if !ok {
		return Mention{}
	}
	// A colon can also be part of a configured server name.
	// Prefer the longest matching name before the URI.
	var m Mention
	for _, server := range servers {
		tail, found := strings.CutPrefix(rest, server)
		if found && len(server) > len(m.Server) && strings.HasPrefix(tail, ":") {
			m = Mention{Server: server, URI: strings.TrimRight(tail[1:], mentionTrim)}
		}
	}

	return m
}

// Blob is binary content for the message.
type Blob struct {
	MIMEType string
	Data     []byte
}

// Attach attaches an image to the message and returns its placeholder
// ("[Image #2]"), or "" when it cannot.
type Attach func(Blob) string

// ResourceBlock is a read resource as the message carries it: each
// content in a <resource> block naming the server, URI, and MIME type,
// with its text, an attached image's placeholder, or a note for other
// binary content. err, when set, is why it could not be read.
func ResourceBlock(server, uri string, r *sdk.ReadResourceResult, err error, attach Attach) string {
	if err != nil {
		return fmt.Sprintf("<resource server=%q uri=%q error=%q></resource>", server, uri, err.Error())
	}
	var parts []string
	for _, c := range r.Contents {
		if c != nil {
			parts = append(parts, contentsText(server, c, attach))
		}
	}
	if len(parts) == 0 {
		return fmt.Sprintf("<resource server=%q uri=%q></resource>", server, uri)
	}

	return strings.Join(parts, "\n")
}

// contentsText is one resource content in a block.
func contentsText(server string, c *sdk.ResourceContents, attach Attach) string {
	open := fmt.Sprintf("<resource server=%q uri=%q", server, c.URI)
	if c.MIMEType != "" {
		open += fmt.Sprintf(" mimeType=%q", c.MIMEType)
	}
	if c.Blob == nil {
		return open + ">\n" + strings.TrimSuffix(c.Text, "\n") + "\n</resource>"
	}

	return open + ">" + blobText(Blob{MIMEType: c.MIMEType, Data: c.Blob}, attach) + "</resource>"
}

// blobText is an attached image's placeholder, or what the content is.
func blobText(b Blob, attach Attach) string {
	if strings.HasPrefix(b.MIMEType, "image/") && attach != nil {
		if label := attach(b); label != "" {
			return label
		}
	}

	return fmt.Sprintf("(%d bytes of %s, not shown)", len(b.Data), cmp.Or(b.MIMEType, "binary content"))
}

// beforeResources recognizes the TUI's appended resources and the
// embedded blocks and links in PromptText, including a first message
// or an assistant message. A server controls the entire resource and
// can include a closing tag, so never resume scanning after a marker.
func beforeResources(body string) (string, bool) {
	if !strings.Contains(body, "resource ") {
		return body, false
	}
	for rest := body; ; {
		part, more, ok := strings.Cut(rest, "\n\n")
		// A message ending in a newline overlaps the first byte
		// of the separator. Keep that newline in the submission.
		leading := len(part) - len(strings.TrimLeft(part, "\n"))
		part = strings.TrimPrefix(part[leading:], "Assistant: ")
		if strings.HasPrefix(part, "<resource server=") || legacyResourceLink(part) {
			return body[:max(0, len(body)-len(rest)+leading-2)], true
		}
		if !ok {
			return body, false
		}
		rest = more
	}
}

// Older prompts wrote an entire paragraph as [resource name: URI].
// A Markdown link or an ordinary bracketed label may also start this way.
func legacyResourceLink(part string) bool {
	name, ok := strings.CutPrefix(part, "[resource ")
	if !ok || !strings.HasSuffix(name, "]") {
		return false
	}
	// URI hosts can be IPv6 literals in square brackets.
	return strings.Contains(name, ": ") && !strings.Contains(name, "](") && !strings.Contains(name, "][")
}

// SubmissionText keeps the user's words, including resource mentions,
// without appended resource contents, generated notices or image tags.
func SubmissionText(text string) string {
	body, _ := images.Split(text)
	words, _ := beforeResources(body)

	return words
}

// PathText masks recognized resource mentions before a task scanner can
// interpret their URIs as filenames or line numbers. Keep the byte count
// for replay budgets. A true result flag means a partial replay probe has
// reached a resource boundary and can stop decoding the message.
func PathText(text string, servers []string) (string, bool) {
	body, _ := images.Split(text)
	words, attached := beforeResources(body)
	if !strings.Contains(words, "@") || !strings.Contains(words, ":") {
		return words, attached
	}
	// An attachment can outlive its server configuration. Trust only
	// the initial generated header. The body can forge later headers.
	if attached {
		if attr, ok := strings.CutPrefix(body[len(words):], "\n\n<resource server="); ok {
			quoted, err := strconv.QuotedPrefix(attr)
			if err != nil {
				attached = false // a probe may have split the server name
			} else if name, err := strconv.Unquote(quoted); err == nil && !slices.Contains(servers, name) {
				servers = append(slices.Clip(servers), name)
			}
		}
	}
	if len(servers) == 0 {
		return words, attached
	}
	var masked []byte
	end := 0
	for word := range strings.FieldsSeq(words) {
		start := end + strings.Index(words[end:], word)
		end = start + len(word)
		if resourceMention(word, servers).URI == "" {
			continue
		}
		if masked == nil {
			masked = []byte(words)
		}
		for i := start; i < end; i++ {
			masked[i] = ' '
		}
	}
	if masked == nil {
		return words, attached
	}

	return string(masked), attached
}

// ResourcesOmitted stands for a message's resource blocks in
// WithoutResources.
const ResourcesOmitted = "[MCP resources attached, not shown]"

// WithoutResources is a message without the resource blocks its mentions
// added, which an MCP server wrote and not the user, so a message of
// resources alone does not reset the auto-reviewer's breaker. The mentions
// and image tags stay; a text the user typed with such a block in it is
// cut there too. Trust does not come from it: the user's stamp names the
// span they typed (session.SendUser).
func WithoutResources(text string) string {
	body, imgs := images.Split(text)
	words, ok := beforeResources(body)
	if !ok {
		return text
	}

	if words != "" {
		words += "\n\n"
	}

	return images.Join(words+ResourcesOmitted, imgs)
}

// PromptText turns a prompt's messages into one user message, as Claude
// Code puts a prompt's result into the conversation: the messages' text in
// order, an assistant message marked as such, embedded resources as
// resource blocks, and images attached.
func PromptText(server string, r *sdk.GetPromptResult, attach Attach) string {
	var parts []string
	for _, msg := range r.Messages {
		if msg == nil || msg.Content == nil {
			continue
		}
		var text string
		switch c := msg.Content.(type) {
		case *sdk.TextContent:
			text = c.Text
		case *sdk.ImageContent:
			text = blobText(Blob{MIMEType: c.MIMEType, Data: c.Data}, attach)
		case *sdk.AudioContent:
			text = blobText(Blob{MIMEType: c.MIMEType, Data: c.Data}, nil)
		case *sdk.ResourceLink:
			// Quote both fields so even newlines or a fake link in a name
			// cannot obscure the resource boundary.
			text = fmt.Sprintf("<resource server=%q uri=%q name=%q></resource>", server, c.URI, c.Name)
		case *sdk.EmbeddedResource:
			if c.Resource == nil {
				continue
			}
			text = contentsText(server, c.Resource, attach)
		default:
			continue
		}
		if msg.Role == "assistant" {
			text = "Assistant: " + text
		}
		parts = append(parts, text)
	}

	return strings.Join(parts, "\n\n")
}

// SplitArgs splits a slash command's arguments at spaces, keeping what is
// in double or single quotes together, as Claude Code reads
// /mcp__jira__create_issue "Bug in login flow" high.
func SplitArgs(s string) []string {
	var (
		out    []string
		cur    strings.Builder
		quote  rune
		inWord bool
	)
	for _, r := range s {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, inWord = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		out = append(out, cur.String())
	}

	return out
}
