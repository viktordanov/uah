package embedded

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/patch"
)

// patchRules shares the submit-time loader. A patch can name new paths
// or find that their instructions have changed. The first call then
// returns the rules, without applying or approving anything. Only a
// separate call made after the model saw those rules may proceed.
type patchRules struct {
	prepared *preparedState
	source   ruleSource
	baseline string
	input    func() []llm.Item
	// Notices are rebuilt by the patch result translator on replay.
	// Only the matching call and response in the model request count.
	pending sync.Map
}

type ruleNotice struct {
	callID, response string
}

func (w *wiring) patchRules(sessionID string) *patchRules {
	if w.prepared == nil || w.prepared.source == nil {
		return nil
	}
	return &patchRules{
		prepared: w.prepared,
		source:   *w.prepared.source,
		baseline: w.prepared.baseline,
		input: func() []llm.Item {
			last, _ := w.e.last.get(sessionID)
			if last.live == nil {
				return nil
			}

			return last.live.req.Input
		},
	}
}

// visible replays only the actual model input after compaction. User
// messages, shell output and a warning that has not reached the model
// cannot establish that an instruction was supplied.
func (g *patchRules) visible() map[string]string {
	seen := map[string]string{contextprep.InstructionsTopic: g.baseline}
	calls := make(map[string]bool)
	for _, item := range g.input() {
		switch m := item.Data.(type) {
		case llm.Message:
			if m.Role == llm.RoleDeveloper {
				if m.Text == contextprep.WithdrawRules() {
					clear(seen)
					clear(calls)
				}
				if topic := contextprep.Topic(m.Text); topic != "" {
					seen[topic] = g.prepared.shown(topic, m.Text)
				}
			}
		case llm.ToolCall:
			calls[m.CallID] = m.Name == patch.ToolName
		case llm.ToolResult:
			match := calls[m.CallID]
			delete(calls, m.CallID)
			if !match || len(m.Output) != 1 || !strings.HasPrefix(m.Output[0].Value, reviewRules) {
				continue
			}
			key := ruleNotice{m.CallID, fingerprint(m.Output[0].Value)}
			if value, ok := g.pending.Load(key); ok {
				versions, _ := value.(map[string]string)
				maps.Copy(seen, versions)
			}
		}
	}

	return seen
}

const reviewRules = "apply_patch paused. No files written. Review these current instructions before submitting a new patch."

// Check the caller's spelling only for a new patch. Approved jobs use
// their saved targets and recheck rules in the original workspace.
func (g *patchRules) targetRoot(cwd string) (string, string) {
	if g == nil {
		return cwd, ""
	}
	scope, root := g.source.Project, g.source.Workspace
	if !scope.MatchesWorkspace(cwd) || cwd != root && !scope.MatchesWorkspace(root) {
		return "", "apply_patch could not check the instructions: instruction workspace changed since setup"
	}

	return root, ""
}

// check runs before asking for write permission. It binds a successful
// check to the plan for one last comparison just before writing.
func (g *patchRules) check(targets patch.Targets) (*patchRuleCheck, string) {
	if g == nil {
		return nil, ""
	}
	current, err := g.source.patchUpdates(targets)
	if err != nil {
		return nil, "apply_patch could not check the instructions: " + err.Error()
	}
	seen := g.visible()
	changed := false
	// A notice counts only if it can reach the model in full. Send
	// whole updates in order and leave the rest for the next call.
	var response strings.Builder
	response.WriteString(reviewRules)
	remaining := operation.DefaultMaxOutputLength - utf8.RuneCountInString(reviewRules)
	for _, rule := range current {
		topic := contextprep.Topic(rule.text)
		if rule.empty && seen[topic] == "" {
			continue
		}
		version := rule.version
		if coversRule(seen[topic], version) {
			continue
		}
		header := fmt.Sprintf("\n\n%d %s\n", len(rule.text), version)
		// Frames slice by byte offset. BoundOutput limits the entire
		// serialized status, including its headers, in Unicode code points.
		cost := utf8.RuneCountInString(header) + utf8.RuneCountInString(rule.text)
		if cost > remaining {
			if !changed {
				return nil, "apply_patch stopped. No files written. The instruction notice exceeds the tool output limit. Shorten the project instructions before retrying."
			}
			break
		}
		remaining -= cost
		response.WriteString(header)
		response.WriteString(rule.text)
		changed = true
	}
	if changed {
		return nil, response.String()
	}

	return &patchRuleCheck{Source: g.source, Digest: current.digest()}, ""
}

func patchRefusal(status tool.CallStatus, ops []operation.Operation) bool {
	return !status.ErrorTruncated && len(status.WaitingFor) == 0 && len(ops) == 0 && strings.HasPrefix(status.Error, reviewRules+"\n\n")
}

// A prefetch can be discarded. Only record a refusal when the
// coordinator takes this call's decision, as replay does for its status.
func (g *patchRules) refusal(callID, reason string) submit {
	status := tool.ErrorStatus(reason, 0)
	if !patchRefusal(status, nil) {
		return refuse(status)
	}
	_, updates := decodeNotice(status.Error)
	source := patchSource(callID, status.Error)

	return func(tool.Context) tool.CallStatus {
		g.prepared.mu.Lock()
		defer g.prepared.mu.Unlock()
		for _, update := range updates {
			update.source = source
			g.prepared.recordPatch(update, 0)
		}

		return status
	}
}

// notice restores the exact versions from a stored patch refusal, on
// the original run and on replay. The model sees only the notice text.
// Byte lengths keep a rule containing update tags from injecting another
// topic. An incomplete frame never acknowledges any of its contents.
func (g *patchRules) notice(callID, status string) string {
	text, updates := decodeNotice(status)
	if g != nil && len(updates) > 0 {
		versions := make(map[string]string)
		for _, update := range updates {
			versions[contextprep.Topic(update.text)] = update.version
		}
		g.pending.Store(ruleNotice{callID, fingerprint(text)}, versions)
	}

	return text
}

func decodeNotice(status string) (string, ruleUpdates) {
	body, ok := strings.CutPrefix(status, reviewRules+"\n\n")
	if !ok {
		return status, nil
	}
	var text strings.Builder
	text.WriteString(reviewRules)
	var updates ruleUpdates
	for {
		header, rest, found := strings.Cut(body, "\n")
		length, version, _ := strings.Cut(header, " ")
		n, err := strconv.Atoi(length)
		if !found || err != nil || n < 1 || n > len(rest) {
			return status, nil
		}
		update := rest[:n]
		topic := contextprep.Topic(update)
		sum := fingerprint(update)
		if topic == contextprep.InstructionsTopic {
			if version != sum || update == contextprep.WithdrawRules() {
				return status, nil
			}
		} else if !strings.HasPrefix(topic, contextprep.DirectoryPrefix) || (version != sum && !strings.HasSuffix(version, "."+sum)) {
			return status, nil
		}
		text.WriteString("\n\n")
		text.WriteString(update)
		updates = append(updates, ruleUpdate{text: update, version: version})
		if len(rest) == n {
			break
		}
		body, ok = strings.CutPrefix(rest[n:], "\n\n")
		if !ok {
			return status, nil
		}
	}

	return text.String(), updates
}

// patchRuleCheck travels with the job. A rule change during approval or
// while another tool is running invalidates the plan. uah never retries it.
type patchRuleCheck struct {
	Source ruleSource
	Digest string
}

func (c *patchRuleCheck) verify(targets patch.Targets) error {
	if c == nil {
		return nil
	}
	rules, err := c.Source.patchUpdates(targets)
	if err != nil {
		return fmt.Errorf("apply_patch could not recheck the instructions: %w", err)
	}
	if c.Digest != rules.digest() {
		return errors.New("apply_patch stopped. No files written. Instructions changed since the patch was checked. Review the current rules before submitting a new patch")
	}

	return nil
}

type ruleUpdate struct {
	text, version string
	source        string // identity of the typed refusal, until superseded
	empty         bool
}

type ruleUpdates []ruleUpdate

func (u ruleUpdates) digest() string {
	var sums strings.Builder
	for _, r := range u {
		// Creating an empty directory introduces no new instruction.
		// Changes to or from a real file still change this digest.
		if !r.empty {
			sums.WriteString(fingerprint(r.version))
		}
	}

	return fingerprint(sums.String())
}

func (s ruleSource) patchUpdates(targets patch.Targets) (ruleUpdates, error) {
	project, err := s.workspaceText()
	if err != nil {
		return nil, err
	}
	// Do not apply prose-oriented filtering to an unrepresentable
	// target. Silently losing a whole path would lose its parents too.
	for _, path := range targets {
		if path == "" || len(path) > 4096 || !utf8.ValidString(path) || strings.ContainsFunc(path, unicode.IsControl) {
			return nil, errors.New("invalid instruction target path")
		}
	}
	nested, err := s.nested(slices.Collect(maps.Values(targets)))
	if err != nil {
		return nil, err
	}
	workspace := contextprep.Update(contextprep.InstructionsTopic, project)
	updates := ruleUpdates{{text: workspace, version: fingerprint(workspace)}}
	for _, rule := range nested {
		text := directoryUpdate(rule)
		updates = append(updates, ruleUpdate{text: text, version: directoryVersion(rule, text), empty: rule.File == ""})
	}

	return updates, nil
}
