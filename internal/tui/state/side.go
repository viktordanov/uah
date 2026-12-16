package state

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/viktordanov/uah/internal/engine"
)

// EffSide opens a panel in the terminal. The reducer never stores the
// question, an answer, a reference to the panel, or an unfinished request.
type EffSide struct{ Question string }

func (EffSide) effect() {}

func cmdSide(_ *State, question string) []Effect {
	// A startup argument bypasses the composer's input sanitization.
	if len(question) <= engine.SideQuestionBytes {
		question = displayText(question)
	}

	return []Effect{EffSide{Question: question}}
}

// SideDraft also covers a canceled inline question and a multiline paste.
func SideDraft(text string) bool {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/btw") {
		return false
	}
	name, _, ok := commandLine(text)
	return ok && name == "btw"
}

// SideChat belongs only to one open panel. Keep complete pairs and a
// frozen excerpt of already displayed conversation, never a State or Item.
type SideChat struct {
	excerpt []engine.SideMessage
	Pairs   []engine.SideMessage
	Omitted bool
}

func (s State) NewSideChat() SideChat {
	var chat SideChat
	left := engine.SideExcerptBytes
	for i := len(s.Items) - 1; i >= 0 && left > 0 && len(chat.excerpt) < engine.SideExcerptMessages; i-- {
		item := &s.Items[i]
		if item.contextCut || item.Kind == KindHistoryPage {
			// A page outside the visible history may contain a clear.
			break
		}
		switch item.Kind {
		case KindUser:
			if item.Input != InputDelivered {
				continue
			}
		case KindAssistant:
			if item.Streaming {
				continue
			}
		default:
			continue
		}
		text := item.Text
		clipped := len(text) > left
		if clipped {
			at := len(text) - left
			for at < len(text) && !utf8.RuneStart(text[at]) {
				at++
			}
			text = text[at:]
		}
		if text != "" {
			chat.excerpt = append(chat.excerpt, engine.SideMessage{Assistant: item.Kind == KindAssistant, Text: strings.Clone(text)})
		}
		if clipped {
			break
		}
		left -= len(text)
	}
	slices.Reverse(chat.excerpt)

	return chat
}

// Input never shares storage that eviction will clear.
func (chat SideChat) Input(question string) engine.SideInput {
	return engine.SideInput{Excerpt: slices.Clone(chat.excerpt), Pairs: slices.Clone(chat.Pairs), Question: question}
}

// Add retains a completed exchange only. Never render provider controls.
func (chat *SideChat) Add(question, answer string) bool {
	if len(question) > engine.SideQuestionBytes || len(answer) > engine.SideAnswerBytes ||
		!utf8.ValidString(question) || !utf8.ValidString(answer) {
		return false
	}
	question, answer = displayText(question), displayText(answer)
	if question == "" || answer == "" {
		return false
	}
	left := engine.SideHistoryBytes - len(question) - len(answer)
	start := len(chat.Pairs)
	for start >= 2 && len(chat.Pairs)-start+2 < engine.SideMessages {
		left -= len(chat.Pairs[start-2].Text) + len(chat.Pairs[start-1].Text)
		if left < 0 {
			break
		}
		start -= 2
	}
	if start > 0 {
		chat.Pairs = slices.Delete(chat.Pairs, 0, start)
		chat.Omitted = true
	}
	chat.Pairs = append(chat.Pairs, engine.SideMessage{Text: strings.Clone(question)}, engine.SideMessage{Assistant: true, Text: strings.Clone(answer)})

	return true
}

// SideCommand blocks command dispatch as well as accidental forwarding
// of commands to the provider. An absolute path remains ordinary text.
func SideCommand(text string) bool { return isCommand(strings.TrimSpace(text)) }
