package bubble

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/tui/state"
	"github.com/viktordanov/uah/internal/tui/term"
)

// resourceListTimeout bounds listing the resources for the "@" menu.
const resourceListTimeout = 10 * time.Second

// runMCP runs the MCP prompt and resource effects; ok is false for any
// other effect.
func (m Model) runMCP(e state.Effect) (term.Cmd, bool) {
	sess, ctx, store := m.sess, m.ctx, m.deps.Images
	manager := func() *mcp.Manager {
		if sess == nil {
			return nil
		}

		return sess.MCP()
	}
	switch e := e.(type) {
	case state.EffLoadMCPPrompts:
		return func() term.Msg {
			prompts := []mcp.Prompt{}
			if mg := manager(); mg != nil {
				prompts = append(prompts, mg.Prompts()...)
			}

			return state.MCPPromptsLoaded{Prompts: prompts}
		}, true
	case state.EffLoadMCPResources:
		return func() term.Msg {
			resources := []mcp.ResourceRef{}
			if mg := manager(); mg != nil {
				ctx, cancel := context.WithTimeout(ctx, resourceListTimeout)
				defer cancel()
				resources = append(resources, mg.Resources(ctx)...)
			}

			return state.MCPResourcesLoaded{Resources: resources}
		}, true
	case state.EffRunPrompt:
		return m.calls.next(func() term.Msg {
			mg := manager()
			if mg == nil {
				return state.Failed{Err: errNoSession}
			}
			r, err := mg.GetPrompt(ctx, e.Prompt, e.Args)
			if err != nil {
				return state.Failed{Err: err}
			}
			var imgs []images.Image
			text := mcp.PromptText(e.Prompt.Server, r, attacher(store, &imgs))
			if strings.TrimSpace(text) == "" {
				return state.Failed{Err: errEmptyPrompt}
			}
			if _, err := sess.Submit(images.Join(text, imgs)); err != nil {
				return state.Failed{Err: err}
			}

			return nil
		}), true
	}

	return nil, false
}

// withResources reads the MCP resources a message names ("@server:uri")
// and adds them after its text, as Claude Code attaches them: a
// <resource> block each, images attached. A resource that cannot be read
// says why in its block, so the message still goes.
func withResources(ctx context.Context, mg *mcp.Manager, store *images.Store, text string) (string, int) {
	body, imgs := images.Split(text)
	// A draft restored from an earlier message (a rewind, a withdrawn
	// queued message) can hold the resources a server attached then: the
	// user's words end before them.
	authored := len(text)
	if words := mcp.SubmissionText(text); len(words) < len(body) {
		authored = len(strings.TrimRight(words, "\n"))
	}
	if mg == nil || !strings.Contains(text, "@") {
		return text, authored
	}
	mentions := mcp.Mentions(body, mg.Names())
	if len(mentions) == 0 {
		return text, authored
	}
	attach := attacher(store, &imgs)
	blocks := make([]string, 0, len(mentions))
	for _, mn := range mentions {
		_, r, err := mg.ReadResource(ctx, mn.Server, mn.URI)
		blocks = append(blocks, mcp.ResourceBlock(mn.Server, mn.URI, r, err, attach))
	}

	words := strings.TrimRight(body, "\n")

	return images.Join(words+"\n\n"+strings.Join(blocks, "\n"), imgs), min(authored, len(words))
}

// attacher stores an MCP image for the message and labels it after the
// message's other images.
func attacher(store *images.Store, imgs *[]images.Image) mcp.Attach {
	return func(b mcp.Blob) string {
		if store == nil {
			return ""
		}
		img, err := store.Put(b.Data)
		if err != nil {
			return ""
		}
		for n := len(*imgs) + 1; ; n++ {
			label := images.Label(n)
			if !slices.ContainsFunc(*imgs, func(i images.Image) bool { return i.Label == label }) {
				img.Label = label

				break
			}
		}
		*imgs = append(*imgs, img)

		return img.Label
	}
}
