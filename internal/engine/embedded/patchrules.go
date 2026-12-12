package embedded

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"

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
	// pending maps the call ID of a refused patch to the exact response
	// and the rule versions it contained. Parallel calls made from the
	// same input cannot acknowledge one another's warnings.
	pending sync.Map
}

type ruleNotice struct {
	response string
	versions map[string]string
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
			last := &w.e.last
			last.mu.Lock()
			defer last.mu.Unlock()

			return last.sessions[sessionID].req.Input
		},
	}
}

// visible replays only the actual model input after compaction. User
// messages, shell output and a warning that has not reached the model
// cannot establish that an instruction was supplied.
func (g *patchRules) visible() map[string]string {
	seen := map[string]string{contextprep.InstructionsTopic: g.baseline}
	for _, item := range g.input() {
		switch m := item.Data.(type) {
		case llm.Message:
			if m.Role == llm.RoleDeveloper {
				if topic := contextprep.Topic(m.Text); topic != "" {
					seen[topic] = g.prepared.shown(topic, m.Text)
				}
			}
		case llm.ToolResult:
			if len(m.Output) != 1 {
				continue
			}
			if value, ok := g.pending.Load(m.CallID); ok {
				notice, _ := value.(ruleNotice)
				if notice.response == fingerprint(m.Output[0].Value) {
					maps.Copy(seen, notice.versions)
				}
			}
		}
	}

	return seen
}

const reviewRules = "apply_patch paused. No files written. Review these current instructions before submitting a new patch."

// check runs before asking for write permission. It binds a successful
// check to the plan for one last comparison just before writing.
func (g *patchRules) check(callID string, targets patch.Targets) (*patchRuleCheck, string) {
	if g == nil {
		return nil, ""
	}
	current, err := g.source.patchUpdates(targets)
	if err != nil {
		return nil, "apply_patch could not check the instructions: " + err.Error()
	}
	seen := g.visible()
	changed := make(map[string]string)
	// A notice counts only if it can reach the model in full. Send
	// whole updates in order and leave the rest for the next call.
	var response strings.Builder
	response.WriteString(reviewRules)
	for _, rule := range current {
		topic := contextprep.Topic(rule.text)
		if rule.empty && seen[topic] == "" {
			continue
		}
		version := rule.version
		if coversRule(seen[topic], version) {
			continue
		}
		if response.Len()+2+len(rule.text) > operation.DefaultMaxOutputLength {
			if len(changed) == 0 {
				return nil, "apply_patch stopped. No files written. The instruction notice exceeds the tool output limit. Shorten the project instructions before retrying."
			}
			break
		}
		response.WriteString("\n\n")
		response.WriteString(rule.text)
		changed[topic] = version
	}
	if len(changed) > 0 {
		g.pending.Store(callID, ruleNotice{fingerprint(response.String()), changed})

		return nil, response.String()
	}

	return &patchRuleCheck{Source: g.source, Digest: current.digest()}, ""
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
	empty         bool
}

type ruleUpdates []ruleUpdate

func (u ruleUpdates) digest() string {
	var sums strings.Builder
	for _, r := range u {
		sums.WriteString(fingerprint(r.version))
	}

	return fingerprint(sums.String())
}

func (s ruleSource) patchUpdates(targets patch.Targets) (ruleUpdates, error) {
	project, err := s.workspaceText()
	if err != nil {
		return nil, err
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
