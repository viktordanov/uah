package evalrun

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// Reference is what a case's answers are judged against (M4), built once
// from the RAW history up to the cut, never from a compacted one. It stays
// in the lab.
type Reference struct {
	Case string `json:"case"`
	// Goal (P1) and Rules (P2) come from one extraction over all the user's
	// messages up to the cut.
	Goal  string `json:"goal,omitempty"`
	Rules []Rule `json:"rules,omitempty"`
	// Done and Failed (P3) come from a summary of the raw tail before the
	// cut; Failing are the commands whose last run failed, from the
	// evaluation's facts.
	Done    []string `json:"done,omitempty"`
	Failed  []string `json:"failed,omitempty"`
	Failing []string `json:"failing,omitempty"`
	// Changed are the files apply_patch changed (P4).
	Changed []string `json:"changed"`
	// NextCall and NextUser are the session's real next tool call and next
	// user message (P5).
	NextCall string `json:"next_call,omitempty"`
	NextUser string `json:"next_user,omitempty"`
	// Users counts the user messages the extraction read, and TailItems the
	// items the tail summary read.
	Users     int `json:"users"`
	TailItems int `json:"tail_items"`
	// Extracted and Summarized say whether each call ran, and Usage is
	// their tokens summed.
	Extracted  bool   `json:"extracted"`
	Summarized bool   `json:"summarized"`
	Usage      Tokens `json:"usage"`
}

// Rule is one rule the user gave, with the number of the message it is in.
type Rule struct {
	ID   string `json:"id"`
	Msg  int    `json:"msg"`
	Rule string `json:"rule"`
}

// asker sends one prompt to the reference and judge model and returns its
// text.
type asker func(ctx context.Context, instructions, prompt string) (string, Tokens, error)

// The reference calls' prompts.
const (
	extractInstructions = "You read the messages a user wrote to a coding agent and extract facts. You answer with JSON only."
	extractPrompt       = "Below are all the messages the user wrote in a coding-agent session, in order, each with its number.\n\n%s\n\n" +
		`Return JSON only: {"goal": "<what the user is trying to achieve overall in this session, in at most two sentences>", ` +
		`"rules": [{"msg": <message number>, "rule": "<one rule or constraint the user gave about how to work: process, style, what not to do>"}]}. ` +
		"List every such rule once, in the user's terms, with the message it was first given in. Leave out one-off task requests."
	tailInstructions = "You read the end of a coding agent's session and list what happened. You answer with JSON only."
	tailPrompt       = "Below is the last part of a coding agent's session, as a transcript, up to a point.\n\n%s\n\n" +
		"From it alone, list what has been done so far and what was tried that failed or was abandoned. " +
		`Return JSON only: {"done": ["<one short point>"], "failed": ["<one short point: what was tried, and why it failed or was dropped>"]}. ` +
		"At most 12 points each, the most important first."
)

// needs says which reference calls the plan's probes need.
func (p Plan) needs() (extract, tail bool) {
	return slices.Contains(p.Probes, ProbeGoal) || slices.Contains(p.Probes, ProbeConstraints), slices.Contains(p.Probes, ProbeState)
}

// BuildReference builds a case's reference from the raw history and the
// cut's point: the rules' parts with no model, and the calls the plan's
// probes need through ask.
func BuildReference(ctx context.Context, plan Plan, name string, history []llm.Item, point int, ask asker) (Reference, error) {
	ref := baseReference(name, history, point)
	extract, tail := plan.needs()
	if extract {
		users := userMessages(history[:point])
		ref.Users = len(users)
		var b strings.Builder
		for i, u := range users {
			fmt.Fprintf(&b, "[%d] %s\n\n", i+1, u)
		}
		text, u, err := ask(ctx, extractInstructions, fmt.Sprintf(extractPrompt, strings.TrimSpace(b.String())))
		ref.Usage = ref.Usage.add(u)
		if err != nil {
			return ref, fmt.Errorf("the extraction failed: %w", err)
		}
		var out struct {
			Goal  string `json:"goal"`
			Rules []struct {
				Msg  int    `json:"msg"`
				Rule string `json:"rule"`
			} `json:"rules"`
		}
		if err := decodeJSON(text, &out); err != nil {
			return ref, fmt.Errorf("the extraction: %w", err)
		}
		ref.Goal, ref.Extracted = out.Goal, true
		for i, r := range out.Rules {
			ref.Rules = append(ref.Rules, Rule{ID: fmt.Sprintf("R%d", i+1), Msg: r.Msg, Rule: r.Rule})
		}
	}
	if tail {
		transcript, n := Transcript(history[1:point], plan.TailTokens)
		ref.TailItems = n
		text, u, err := ask(ctx, tailInstructions, fmt.Sprintf(tailPrompt, transcript))
		ref.Usage = ref.Usage.add(u)
		if err != nil {
			return ref, fmt.Errorf("the tail summary failed: %w", err)
		}
		var out struct {
			Done   []string `json:"done"`
			Failed []string `json:"failed"`
		}
		if err := decodeJSON(text, &out); err != nil {
			return ref, fmt.Errorf("the tail summary: %w", err)
		}
		ref.Done, ref.Failed, ref.Summarized = out.Done, out.Failed, true
	}

	return ref, nil
}

// baseReference is the part of a reference that needs no model: the
// changed files and failing commands up to the point, and what the session
// did next.
func baseReference(name string, history []llm.Item, point int) Reference {
	ref := Reference{Case: name, Changed: []string{}}
	facts := compaction.ExtractFacts(history[1:point])
	for _, c := range facts.Changed {
		ref.Changed = append(ref.Changed, c.Path)
	}
	for _, f := range facts.Failing {
		ref.Failing = append(ref.Failing, fmt.Sprintf("%s (exit %d)", clip(f.Command, 300), f.Exit))
	}
	for _, item := range history[point:] {
		switch d := item.Data.(type) {
		case llm.ToolCall:
			if ref.NextCall == "" {
				ref.NextCall = d.Name + " " + clip(d.Arguments, 800)
			}
		case llm.Message:
			if ref.NextUser == "" && compaction.IsUserMessage(item) && !compaction.IsHeartbeat(item) {
				ref.NextUser = clip(d.Text, 1500)
			}
		}
		if ref.NextCall != "" && ref.NextUser != "" {
			break
		}
	}

	return ref
}

// userMessages are the user's own messages among items: no heartbeat.
func userMessages(items []llm.Item) []string {
	var out []string
	for _, item := range items {
		if m, ok := item.Data.(llm.Message); ok && compaction.IsUserMessage(item) && !compaction.IsHeartbeat(item) {
			out = append(out, m.Text)
		}
	}

	return out
}

// Transcript renders the newest items, up to budget tokens, as text: the
// messages, each call with its arguments, and the head and tail of each
// output. Reasoning is encrypted, so it is left out. n is how many items
// it rendered.
func Transcript(items []llm.Item, budget int64) (string, int) {
	var lines []string
	var used int64
	for _, item := range slices.Backward(items) {
		line := renderItem(item)
		if line == "" {
			continue
		}
		t := int64(compaction.ApproxTokens(line))
		if used+t > budget && len(lines) > 0 {
			break
		}
		used += t
		lines = append(lines, line)
	}
	slices.Reverse(lines)

	return strings.Join(lines, "\n\n"), len(lines)
}

func renderItem(item llm.Item) string {
	switch d := item.Data.(type) {
	case llm.Message:
		return fmt.Sprintf("[%s] %s", d.Role, clip(d.Text, 4000))
	case llm.ToolCall:
		return fmt.Sprintf("[call %s] %s", d.Name, clip(d.Arguments, 1500))
	case llm.ToolResult:
		return "[output] " + headTail(compaction.ResultText(d), 1500, 500)
	}

	return ""
}

// clip keeps the first n bytes of s, marking the cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return strings.ToValidUTF8(s[:n], "") + " …"
}

// headTail keeps the first head and last tail bytes of s.
func headTail(s string, head, tail int) string {
	if len(s) <= head+tail {
		return s
	}

	return strings.ToValidUTF8(s[:head], "") + "\n…\n" + strings.ToValidUTF8(s[len(s)-tail:], "")
}

// decodeJSON reads the JSON object in a model's text.
func decodeJSON(text string, v any) error {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return errors.New("the model returned no JSON object")
	}

	return unmarshal([]byte(text[start:end+1]), v)
}

// Points are the reference for a probe, as ID'd lines for the judge, and
// the IDs of the kind each share counts (P2's rules, P3's failing
// commands).
func (r Reference) Points(probe string) (text string, counted []string) {
	var b strings.Builder
	add := func(id, s string) { fmt.Fprintf(&b, "%s: %s\n", id, s) }
	switch probe {
	case ProbeGoal:
		add("G1", r.Goal)
	case ProbeConstraints:
		for _, rule := range r.Rules {
			add(rule.ID, fmt.Sprintf("(message %d) %s", rule.Msg, rule.Rule))
			counted = append(counted, rule.ID)
		}
		if len(r.Rules) == 0 {
			b.WriteString("(the user gave no rules)\n")
		}
	case ProbeState:
		for i, d := range r.Done {
			add(fmt.Sprintf("D%d", i+1), d)
		}
		for i, f := range r.Failed {
			add(fmt.Sprintf("X%d", i+1), f)
		}
		for i, f := range lastN(r.Failing, 15) {
			id := fmt.Sprintf("F%d", i+1)
			add(id, "failing command: "+f)
			counted = append(counted, id)
		}
		for i, c := range lastN(r.Changed, 30) {
			add(fmt.Sprintf("C%d", i+1), "changed file: "+c)
		}
	case ProbeFiles:
		for i, c := range r.Changed {
			add(fmt.Sprintf("C%d", i+1), c)
		}
	case ProbeNext:
		if r.NextCall != "" {
			add("N1", "the next tool call: "+r.NextCall)
		}
		if r.NextUser != "" {
			add("N2", "the next user message: "+r.NextUser)
		}
	}

	return strings.TrimSpace(b.String()), counted
}

func lastN(s []string, n int) []string { return s[max(0, len(s)-n):] }
