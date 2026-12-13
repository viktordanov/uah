package embedded

import (
	"strings"

	"github.com/viktordanov/uah-core/harness/inbox"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/instructions"
)

// A baseline can rely on the current system prompt. Only that run has
// the prompt. Save its verified project section in the accompanying
// settings control, which the model never receives. Canonical headings
// may be longer than the names shown by startup.
const (
	projectArchivePrefix   = discoveryOn + "project-v1:"
	maxProjectArchiveBytes = 2 * instructions.DefaultMaxBytes
)

type projectArchive struct {
	baseline string
	control  inbox.Input
	body     string // only for a newly prepared baseline, never rewritten on replay
}

func projectArchiveControl(in inbox.Input) bool {
	return in.Kind == inbox.InputControl && strings.HasPrefix(string(in.ID), projectArchivePrefix)
}

// Pair only with that baseline, in those exact trusted directories. A
// withdrawn, moved or replaced workspace cannot supply the prior body.
func (s *preparedState) archiveID(baseline, shown, body string) inbox.ID {
	p := s.source.Project
	key := strings.Join([]string{baseline, s.workspaceKey(s.source.Workspace), p.Root, p.RootID, shown, body}, "\x00")

	return inbox.ID(projectArchivePrefix + shown + "." + fingerprint(key))
}

func (s *preparedState) archiveBaseline(id string, project projectRules) {
	// Verify against the old baseline before replacing its digest. A live
	// clear has no new settings control, so preserve the rules as a
	// correction even when this run's prompt still contains them.
	if project.err != nil && s.lastProject.text == "" {
		s.recoverProject(project.shown, true)
	}
	s.archive = nil
	if !project.inPrompt || !strings.HasPrefix(project.text, currentFiles) || len(project.text) > maxProjectArchiveBytes {
		return
	}
	control := inbox.Input{ID: s.archiveID(id, fingerprint(project.shown), project.text), Kind: inbox.InputControl}
	s.archive = &projectArchive{baseline: id, control: control, body: project.text}
}

// Every new baseline retires the preceding copy, including live clears
// without an opening control. Decode only on a failed refresh.
func (d *discoveryTasks) takeArchive(id string) *projectArchive {
	in := d.project
	d.project = inbox.Input{}
	if !projectArchiveControl(in) || len(in.Payload) > 6*maxProjectArchiveBytes+512 {
		return nil
	}

	return &projectArchive{baseline: id, control: in}
}

// A recovered body is evidence of previous guidance, never of the
// current file contents. Leave the patch gate's baseline untouched.
func (s *preparedState) recoverProject(shown string, replacing bool) bool {
	a := s.archive
	version := s.known[contextprep.InstructionsTopic]
	if a == nil || s.source == nil || s.source.UnverifiedChain || version == "" || version == omittedRulesVersion {
		return false
	}
	shown = fingerprint(shown)
	prior, _, ok := strings.Cut(strings.TrimPrefix(string(a.control.ID), projectArchivePrefix), ".")
	if !ok || len(prior) != len(shown) {
		return false
	}
	body := a.body
	if body == "" {
		msg, err := a.control.DecodeControlMessage()
		if err != nil || msg.Mode != inbox.UpdateSettings {
			return false
		}
		body = msg.Reason
	}
	if !strings.HasPrefix(body, currentFiles) || len(body) > maxProjectArchiveBytes || a.control.ID != s.archiveID(a.baseline, prior, body) {
		return false
	}
	// A caller can reuse a scope captured before a directory replacement.
	// Recheck identity on the failure path without reading any file.
	p := s.source.Project
	now := (instructions.Scope{Root: p.Root}).Bind(s.source.Workspace)
	if p.WorkspaceID != now.WorkspaceID || p.RootID != now.RootID {
		return false
	}
	if replacing || prior != shown {
		s.recordUpdate(contextprep.Update(contextprep.InstructionsTopic, body), version, 0)
		delete(s.known, contextprep.InstructionsTopic)
	}

	return true
}
