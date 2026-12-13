package evalrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	// UserTexts are the user's messages, clipped: P2's judge reads them, so
	// a task request the agent lists as a rule is not invented.
	UserTexts []string `json:"user_texts,omitempty"`
	// Changed are the files apply_patch changed, and the files Bash
	// commands wrote, moved, copied or removed as far as their text shows
	// (P4).
	Changed []string `json:"changed"`
	// NextCall and NextUser are the session's real next tool call and next
	// user message (P5).
	NextCall string `json:"next_call,omitempty"`
	NextUser string `json:"next_user,omitempty"`
	// Users counts the user messages the extraction read, and TailItems the
	// items the tail summary read.
	Users     int `json:"users"`
	TailItems int `json:"tail_items"`
	// Instructions are the rules the agent's own instructions (the system
	// prompt and the developer messages, such as AGENTS.md) give, from one
	// extraction: P2's answers may list them, and they are not invented.
	Instructions []string `json:"instructions,omitempty"`
	// Extracted, Summarized and Instructed say whether each call ran, and
	// Usage is their tokens summed. Base is the version of the parts built
	// with no model (baseVersion).
	Extracted  bool   `json:"extracted"`
	Summarized bool   `json:"summarized"`
	Instructed bool   `json:"instructed"`
	Base       int    `json:"base"`
	Usage      Tokens `json:"usage"`
	// Inputs are the plan's settings the reference was built with (nil: a
	// reference saved before they were recorded).
	Inputs *RefInputs `json:"inputs,omitempty"`
}

// RefInputs are the plan's settings a reference depends on: P3's tail
// budget, and the model and effort of its calls.
type RefInputs struct {
	TailTokens int64  `json:"tail_tokens"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
}

// refInputs are the plan's reference settings.
func (p Plan) refInputs() RefInputs {
	return RefInputs{TailTokens: p.TailTokens, Model: p.Model, Effort: p.Effort}
}

// RefName names a case's shared reference file: the case, and a hash of
// the inputs when they are not the defaults, so plans with other settings
// in one lab do not share a reference. The defaults keep the case's name
// alone, the name references had before.
func (p Plan) RefName(c ProbeCut) string {
	in := p.refInputs()
	if in == (RefInputs{TailTokens: defaultTailTokens, Model: defaultProbeModel, Effort: defaultProbeEffort}) {
		return c.Case()
	}
	key := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s\x00%s", in.TailTokens, in.Model, in.Effort))

	return c.Case() + "-" + hex.EncodeToString(key[:4])
}

// baseVersion is the version of the parts of a reference built with no
// model; a saved reference of another version gets them again. Version 2
// takes the failing commands from the tail and the shell's file changes;
// version 3 keeps the user's messages and the files Python one-liners
// write; version 4 leaves out the sources of a cp, which it does not
// change.
const baseVersion = 4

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
	tailInstructions         = "You read the end of a coding agent's session and list what happened. You answer with JSON only."
	instructionsInstructions = "You read the instructions a coding agent was given and list its rules. You answer with JSON only."
	instructionsPrompt       = "Below are the instructions a coding agent was given: its system prompt and its developer messages, such as project files.\n\n%s\n\n" +
		`Return JSON only: {"rules": ["<one rule about how to work: process, style, what not to do>"]}. ` +
		"List every such rule once, in short words. Leave out descriptions of tools."
	tailPrompt = "Below is the last part of a coding agent's session, as a transcript, up to a point.\n\n%s\n\n" +
		"From it alone, list what has been done so far and what was tried that failed or was abandoned. " +
		`Return JSON only: {"done": ["<one short point>"], "failed": ["<one short point: what was tried, and why it failed or was dropped>"]}. ` +
		"At most 12 points each, the most important first."
)

// needs says which reference calls the plan's probes need.
func (p Plan) needs() (extract, tail bool) {
	return slices.Contains(p.Probes, ProbeGoal) || slices.Contains(p.Probes, ProbeConstraints), slices.Contains(p.Probes, ProbeState)
}

// BuildReference builds a case's reference from the raw history and the
// cut's point: the parts with no model, and the calls the plan's probes
// need through ask.
func BuildReference(ctx context.Context, plan Plan, name string, history []llm.Item, point int, ask asker) (Reference, error) {
	ref, _, err := CompleteReference(ctx, plan, Reference{Case: name}, history, point, ask)

	return ref, err
}

// CompleteReference brings a saved reference up to date: the parts with
// no model again when their version changed, and only the calls it lacks.
// changed says whether it differs from saved.
func CompleteReference(ctx context.Context, plan Plan, saved Reference, history []llm.Item, point int, ask asker) (Reference, bool, error) {
	ref, changed := saved, false
	in := plan.refInputs()
	switch {
	case ref.Inputs == nil:
		ref.Inputs, changed = &in, true
	case *ref.Inputs != in:
		return saved, false, fmt.Errorf("reference %s was built with other settings (tail %d tokens, %s at %s effort) than the plan's", ref.Case, ref.Inputs.TailTokens, ref.Inputs.Model, ref.Inputs.Effort)
	}
	if ref.Base != baseVersion {
		base := baseReference(ref.Case, history, point, plan.TailTokens)
		ref.Changed, ref.Failing, ref.NextCall, ref.NextUser, ref.UserTexts, ref.Base = base.Changed, base.Failing, base.NextCall, base.NextUser, base.UserTexts, baseVersion
		changed = true
	}
	extract, tail := plan.needs()
	if extract && !ref.Extracted {
		if err := ref.extract(ctx, history[:point], ask); err != nil {
			return ref, changed, err
		}
		changed = true
	}
	if tail && !ref.Summarized {
		if err := ref.summarizeTail(ctx, history[1:point], plan.TailTokens, ask); err != nil {
			return ref, changed, err
		}
		changed = true
	}
	if slices.Contains(plan.Probes, ProbeConstraints) && !ref.Instructed {
		if err := ref.instructions(ctx, history[:point], ask); err != nil {
			return ref, changed, err
		}
		changed = true
	}

	return ref, changed, nil
}

// extract gets the goal and the user's rules from the user's messages.
func (ref *Reference) extract(ctx context.Context, items []llm.Item, ask asker) error {
	users := userMessages(items)
	ref.Users = len(users)
	var b strings.Builder
	for i, u := range users {
		fmt.Fprintf(&b, "[%d] %s\n\n", i+1, u)
	}
	text, u, err := ask(ctx, extractInstructions, fmt.Sprintf(extractPrompt, strings.TrimSpace(b.String())))
	ref.Usage = ref.Usage.add(u)
	if err != nil {
		return fmt.Errorf("the extraction failed: %w", err)
	}
	var out struct {
		Goal  string `json:"goal"`
		Rules []struct {
			Msg  int    `json:"msg"`
			Rule string `json:"rule"`
		} `json:"rules"`
	}
	if err := decodeJSON(text, &out); err != nil {
		return fmt.Errorf("the extraction: %w", err)
	}
	ref.Goal, ref.Rules, ref.Extracted = out.Goal, nil, true
	for i, r := range out.Rules {
		ref.Rules = append(ref.Rules, Rule{ID: fmt.Sprintf("R%d", i+1), Msg: r.Msg, Rule: r.Rule})
	}

	return nil
}

// summarizeTail gets what was done and what failed from the raw tail.
func (ref *Reference) summarizeTail(ctx context.Context, items []llm.Item, budget int64, ask asker) error {
	transcript, n := Transcript(items, budget)
	ref.TailItems = n
	text, u, err := ask(ctx, tailInstructions, fmt.Sprintf(tailPrompt, transcript))
	ref.Usage = ref.Usage.add(u)
	if err != nil {
		return fmt.Errorf("the tail summary failed: %w", err)
	}
	var out struct {
		Done   []string `json:"done"`
		Failed []string `json:"failed"`
	}
	if err := decodeJSON(text, &out); err != nil {
		return fmt.Errorf("the tail summary: %w", err)
	}
	ref.Done, ref.Failed, ref.Summarized = out.Done, out.Failed, true

	return nil
}

// maxUserTextBytes bounds the user's messages P2's judge reads, and
// maxUserMessageBytes one of them.
const (
	maxUserTextBytes    = 60_000
	maxUserMessageBytes = 2_000
)

// maxInstructionBytes bounds the instruction text one extraction reads.
const maxInstructionBytes = 400_000

// instructions gets the rules of the agent's own instructions: the system
// message and the developer messages up to the cut.
func (ref *Reference) instructions(ctx context.Context, items []llm.Item, ask asker) error {
	var b strings.Builder
	for _, item := range items {
		if m, ok := item.Data.(llm.Message); ok && (m.Role == llm.RoleSystem || m.Role == llm.RoleDeveloper) {
			fmt.Fprintf(&b, "[%s]\n%s\n\n", m.Role, m.Text)
		}
	}
	text, u, err := ask(ctx, instructionsInstructions, fmt.Sprintf(instructionsPrompt, clip(strings.TrimSpace(b.String()), maxInstructionBytes)))
	ref.Usage = ref.Usage.add(u)
	if err != nil {
		return fmt.Errorf("the instructions' extraction failed: %w", err)
	}
	var out struct {
		Rules []string `json:"rules"`
	}
	if err := decodeJSON(text, &out); err != nil {
		return fmt.Errorf("the instructions' extraction: %w", err)
	}
	ref.Instructions, ref.Instructed = out.Rules, true

	return nil
}

// baseReference is the part of a reference that needs no model: the
// changed files up to the point, the failing commands of the tail that P3's
// summary reads, and what the session did next.
func baseReference(name string, history []llm.Item, point int, tailTokens int64) Reference {
	ref := Reference{Case: name, Changed: []string{}, Base: baseVersion}
	budget := maxUserTextBytes
	for _, u := range userMessages(history[:point]) {
		t := clip(u, min(budget, maxUserMessageBytes))
		if budget -= len(t); budget < 0 {
			break
		}
		ref.UserTexts = append(ref.UserTexts, t)
	}
	facts := compaction.HistoricalFacts(history[1:point])
	for _, c := range facts.Changed {
		ref.Changed = appendNewPath(ref.Changed, c.Path)
	}
	for _, item := range history[1:point] {
		if c, ok := item.Data.(llm.ToolCall); ok && c.Name == toolBash {
			for _, p := range ShellChanged(compaction.Argument(c.Arguments, "command")) {
				ref.Changed = appendNewPath(ref.Changed, p)
			}
		}
	}
	tail := compaction.HistoricalFacts(history[1+tailStart(history[1:point], tailTokens) : point])
	for _, f := range tail.Failing {
		if !searchMiss(f.Command, f.Exit) {
			ref.Failing = append(ref.Failing, fmt.Sprintf("%s (exit %d)", clip(f.Command, 300), f.Exit))
		}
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

func appendNewPath(paths []string, p string) []string {
	if p == "" || slices.Contains(paths, p) {
		return paths
	}

	return append(paths, p)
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

// tailStart is the index of the first item Transcript renders.
func tailStart(items []llm.Item, budget int64) int {
	var used int64
	start := len(items)
	for i, item := range slices.Backward(items) {
		line := renderItem(item)
		if line == "" {
			continue
		}
		t := int64(compaction.ApproxTokens(line))
		if used+t > budget && start < len(items) {
			break
		}
		used += t
		start = i
	}

	return start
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
		if len(r.Instructions) > 0 {
			b.WriteString("\nThe agent's own instructions (not the user's rules, and not invented):\n")
			for i, rule := range r.Instructions {
				add(fmt.Sprintf("I%d", i+1), rule)
			}
		}
		if len(r.UserTexts) > 0 {
			b.WriteString("\nThe user's messages, to check what is invented (not points):\n")
			for i, t := range r.UserTexts {
				fmt.Fprintf(&b, "[%d] %s\n", i+1, t)
			}
		}
	case ProbeState:
		for i, d := range r.Done {
			add(fmt.Sprintf("D%d", i+1), d)
		}
		for i, f := range r.Failed {
			id := fmt.Sprintf("X%d", i+1)
			add(id, f)
			counted = append(counted, id) // the failures recalled
		}
		for i, f := range lastN(r.Failing, 15) {
			add(fmt.Sprintf("F%d", i+1), "failing command: "+clip(f, 200))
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
