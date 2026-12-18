package embedded

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/images"
	uahsession "github.com/viktordanov/uah/internal/session"
)

// pastedImages rewrites a request with the images pasted into its user
// messages, read from the image store in the state directory; with
// Config.RawImages it leaves the request as it is.
func (e *Engine) pastedImages(req llm.Request) llm.Request {
	if e.cfg.RawImages {
		return req
	}

	return withImages(req, images.Store{Dir: images.DirIn(e.cfg.StateDir)}.DataURL)
}

// WithPastedImages is a request as a session in stateDir sends it: each
// image pasted into a user message follows it as a ViewImage call and its
// result. The compaction lab rewrites an expected request with it.
func WithPastedImages(req llm.Request, stateDir string) llm.Request {
	return withImages(req, images.Store{Dir: images.DirIn(stateDir)}.DataURL)
}

// withImages gives the model the images pasted into user messages. The
// runner's llm.Message holds text only (unreal-agent v0.1.1), so a message
// carries its images as tag lines (internal/images), and each request is
// rewritten here: the message loses its tags, and each image follows it as a
// ViewImage call and its result, the one input the runner's Responses
// encoder sends images in. The rewrite depends only on the message and the
// image, not on the message's place (imageCallID), so the prompt cache
// still matches from one request to the next, and after a compaction or an
// elision removes items before the message.
func withImages(req llm.Request, dataURL func(ref string) (string, error)) llm.Request {
	var out []llm.Item
	seen := map[string]int{} // the messages with images so far, by their text
	for i, item := range req.Input {
		msg, ok := item.Data.(llm.Message)
		if !ok || item.Type != llm.ItemMessage || msg.Role != llm.RoleUser {
			if out != nil {
				out = append(out, item)
			}

			continue
		}
		text, imgs := images.Split(msg.Text)
		if len(imgs) == 0 {
			if out != nil {
				out = append(out, item)
			}

			continue
		}
		if out == nil {
			out = append(make([]llm.Item, 0, len(req.Input)+2*len(imgs)), req.Input[:i]...)
		}
		seen[msg.Text]++
		occurrence := seen[msg.Text]
		raw := msg.Text
		// The tag lines end the message, so the user's span, if any, is
		// still its start.
		msg.Text, msg.Origin = text, uahsession.ClipOrigin(msg.Origin, len(text))
		item.Data = msg
		out = append(out, item)
		for n, img := range imgs {
			out = append(out, imageItems(imageCallID(raw, occurrence, n+1, img.Ref), img, dataURL)...)
		}
	}
	if out != nil {
		req.Input = out
	}

	return req
}

// imageCallID names the ViewImage call of a message's nth image (from 1) by
// what stays the same from request to request: the image's file in the
// store, and the message's text with its tag lines. occurrence (from 1)
// tells identical messages apart, and n the same image pasted twice in one
// message. The message's place in the request is not part of it: a
// compaction or an elision removes items before the message, and a new ID
// would change the request's prefix (a prompt-cache miss; on gpt-6.2 the
// server drops the later reasoning).
func imageCallID(text string, occurrence, n int, ref string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d\x00%s", ref, n, occurrence, text))

	return "uah_image_" + hex.EncodeToString(sum[:10])
}

// imageItems are one pasted image as a ViewImage call and its result.
func imageItems(callID string, img images.Image, dataURL func(string) (string, error)) []llm.Item {
	args, _ := json.Marshal(map[string]string{"path": img.Label}) // a string map always encodes
	result := llm.ToolResult{CallID: callID}
	if url, err := dataURL(img.Ref); err != nil {
		result.Output = []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: "Error: " + img.Label + " pasted by the user is no longer available: " + err.Error()}}
	} else {
		result.Output = []llm.ToolResultOutput{
			{Kind: llm.ToolResultImage, Value: url},
			{Kind: llm.ToolResultText, Value: fmt.Sprintf("%s, pasted by the user with their message; %dx%d", img.Label, img.Width, img.Height)},
		}
	}

	return []llm.Item{
		{Type: llm.ItemToolCall, Data: llm.ToolCall{CallID: callID, Name: tool.ViewImageName, Arguments: string(args)}},
		{Type: llm.ItemToolResult, Data: result},
	}
}
