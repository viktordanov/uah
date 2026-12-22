package state

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/session"
)

// NoticeSummary describes a resume's worktree checks or a sequence of
// context corrections. For corrections, ToolGroup.Counts holds the topics.
type NoticeSummary struct {
	Grants      bool
	NotRestored int
	Names       []string // at most the first two affected worktree names
}

// Keep the preceding key on the row. A regroup after paging must respect
// events that separated two notices without putting a row between them.
type noticePart struct {
	previous string
	topic    string // empty for worktree grants
	index    int
	name     string
}

// collectNotice sees every session event, including those without a row.
// Frames, redraws and timer ticks have no bearing on the sequence.
func (s *State) collectNotice(ev any) bool {
	switch ev.(type) {
	case core.Event, Submit, Steer, SwitchAgent, AgentViewOpened, AgentEvents, CloseAgentView:
	default:
		return false
	}
	prior := s.noticeTail
	s.noticeTail = ""
	var it Item
	switch e := ev.(type) {
	case session.Notice:
		r := e.Restore
		if r == nil || e.StartFailed || (e.Level != session.LevelInfo && e.Level != session.LevelWarning) {
			return false
		}
		part := &noticePart{index: r.Index}
		status := "kept"
		if e.Level == session.LevelWarning {
			status = "not restored"
			part.name = noticeLabel(filepath.Base(r.Path))
		}
		it = Item{
			Kind: KindNotice, Key: s.nextKey("notice"), Level: e.Level, notice: part,
			Text: "worktree write grant " + status + " · " + noticeLabel(r.Path),
		}
	case core.DeveloperMessage:
		var ok bool
		it, ok = correctionNotice(e)
		if !ok {
			return false
		}
	default:
		return false
	}
	if _, exists := s.index.at(it.Key); !exists && it.notice != nil {
		it.notice.previous = prior
		s.noticeTail = it.Key
	}
	s.put(it)

	return true
}

func correctionNotice(e core.DeveloperMessage) (Item, bool) {
	if !strings.HasPrefix(e.ID, contextprep.MessageIDPrefix) || e.Text == contextprep.WithdrawRules() {
		return Item{}, false
	}
	it := Item{Kind: KindNotice, Key: "msg:" + e.ID, Level: session.LevelInfo, taskRule: contextprep.IsTaskUpdate(e.Text)}
	topic := contextprep.Topic(e.Text)
	label := topic
	switch {
	case topic == contextprep.InstructionsTopic, strings.HasPrefix(topic, contextprep.DirectoryPrefix) && topic != contextprep.DirectoryPrefix:
		label = "instructions"
	case topic == contextprep.WorkspaceTopic, topic == contextprep.SandboxTopic:
	case it.taskRule:
		// A task check rewinds with the prompt but keeps its own row.
		it.Text = preparedNote(e.Text)

		return it, true
	default:
		return Item{}, false
	}
	it.Text = fmt.Sprintf("context update · %s · %.1f KB", noticeLabel(topic), float64(len(e.Text))/1024)
	it.notice = &noticePart{topic: label}

	return it, true
}

func noticeLabel(text string) string {
	// Unlike multiline approval text, each name must stay on one line.
	return strings.ReplaceAll(strings.ReplaceAll(Escaped(text), "\n", "␊"), "\t", "␉")
}

func (p *noticePart) follows(prev *Item) bool {
	if prev.Key != p.previous || prev.notice == nil || prev.group == nil {
		return false
	}
	if p.topic != "" {
		return prev.notice.topic != ""
	}

	return prev.notice.topic == "" && prev.notice.index+1 == p.index
}

// Reuse the transcript's fold, click and scroll machinery. A notice
// sequence never takes in a tool call or a routine approval.
func (s *State) addNoticeGroup(i int, expanded bool) {
	it := &s.Items[i]
	part := it.notice
	grants := part.topic == ""
	var g *ToolGroup
	if i > 0 {
		prev := &s.Items[i-1]
		if prev.run == it.run && part.follows(prev) {
			g = prev.group
		}
	}
	if g == nil {
		g = &ToolGroup{First: it.Key, Expanded: expanded, Notices: &NoticeSummary{Grants: grants}}
	} else {
		s.redrawn(s.Order(g.First))
		s.redrawn(i)
	}
	g.Last = it.Key
	g.Count++
	it.group = g
	if !grants {
		g.addCount(part.topic, 1)
	} else if it.Level == session.LevelWarning {
		g.Notices.NotRestored++
		if len(g.Notices.Names) < 2 {
			g.Notices.Names = append(g.Notices.Names, part.name)
		}
	}
}
