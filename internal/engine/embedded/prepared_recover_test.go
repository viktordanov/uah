package embedded_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/contextprep"
	"github.com/viktordanov/uah/internal/engine"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/testing/fakellm"
)

// An ordinary interruption strands a task without a clear marker. Hold the
// next run before it can respond, then ask for a live clear. Its boundary
// and directory guidance must account for both runs' unanswered messages.
func TestPreparedContextResumeThenLiveClear(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"ordinary", "sidecar", "changed mode", "updated", "unreadable", "answered", "rejected", "rewound", "opted out", "moved", "legacy", "compacted", "after idle clear", "notification", "attachment"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			defer close(gate)
			ok := fakellm.Reply{Text: "done"}
			replies := []fakellm.Reply{ok}
			if action == "compacted" {
				replies = append(replies, fakellm.Reply{Text: "prior summary"})
			}
			interrupted := fakellm.Reply{Text: "interrupted", Gate: gate}
			switch action {
			case "answered":
				interrupted = ok
			case "rejected":
				interrupted = fakellm.Reply{Fail: 400, FailCode: "invalid_prompt"}
			}
			e := newEnv(t, append(replies, interrupted, ok, ok)...)
			ruleFile(t, e.Workspace, "docs/AGENTS.md", "obsolete policy")
			ruleFile(t, e.Workspace, "api/AGENTS.md", "original policy")
			cfg := preparedConfig(e)
			cfg.InstructionsOff = action == "opted out"
			settings := e.settings().WithMode(approval.ModeWorkspace)
			open := func(id string) (*session.Session, *events) {
				if action == "sidecar" {
					return clearSession(t, e, cfg)(id)
				}
				return preparedSession(t, cfg, settings, id)
			}
			s, ev := open("")
			send(t, s, ev, "read docs/item.md")
			if action == "compacted" {
				require.NoError(t, s.Compact())
			}
			if action == "after idle clear" {
				require.NoError(t, s.Clear())
			}
			task := "read api/item.go"
			var submitted string
			switch action {
			case "notification":
				_, live := s.Inject(task)
				require.True(t, live)
			case "attachment":
				const typed = "check the report"
				task = typed + "\n\n" + task
				_, err := s.SendWithContext(task, len(typed), session.SendAfterRun)
				require.NoError(t, err)
			default:
				in, err := s.Submit(task)
				require.NoError(t, err)
				submitted = in.ID
			}
			waitSeen(t, e.llm, len(replies)+1)
			switch action {
			case "answered":
				require.Equal(t, core.StatusOK, ev.finished().Status)
				ev.idle()
			case "rejected":
				require.Equal(t, core.StatusFailed, ev.finished().Status)
				ev.idle()
			}
			id := s.ID()
			require.NoError(t, s.Close())
			cfg.InstructionsOff = false
			switch action {
			case "changed mode":
				settings = settings.WithMode(approval.ModeReadOnly)
			case "moved":
				settings.Workspace = t.TempDir()
				cfg.Sandbox.Workspace = settings.Workspace
				ruleFile(t, settings.Workspace, "api/AGENTS.md", "unrelated policy")
			case "legacy":
				path := filepath.Join(e.StateDir, "sessions", id+".session.jsonl")
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Contains(t, string(raw), "uah-discovery-on:")
				require.NoError(t, os.WriteFile(path, bytes.ReplaceAll(raw, []byte("uah-discovery-on:"), nil), 0o600))
			}
			entered, release := make(chan struct{}), make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			cfg.BeforeCompact = func(ctx context.Context, _ string, _ compaction.Trigger) error {
				close(entered)
				select {
				case <-release:
					return errors.New("stop summary")
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			s, ev = open(id)
			if action == "rewound" {
				require.NoError(t, s.Rewind(submitted))
			}
			require.NoError(t, s.Compact())
			_, err := s.Submit("resume")
			require.NoError(t, err)
			ev.until("manual compaction", isA[engine.CompactionStarted])
			<-entered
			switch action {
			case "updated":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "replacement policy")
			case "unreadable":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "\xff")
			}
			journalLiveClear(t, s, ev)
			finish()
			require.Equal(t, core.StatusOK, ev.finished().Status)
			ev.idle()
			require.NoError(t, s.Close())
			s, ev = open(id)
			send(t, s, ev, "again")
			reqs := e.llm.Requests()
			require.Len(t, reqs, len(replies)+3)
			want := []string{"resume"}
			if action != "answered" && action != "rewound" {
				want = []string{task, "resume"}
			}
			original, replacement := 1, 0
			switch action {
			case "updated":
				original, replacement = 0, 1
			case "answered", "rewound", "opted out", "moved", "attachment", "notification":
				original = 0
			}
			for _, req := range reqs[len(reqs)-2:] {
				assert.Equal(t, want, req.UserTexts)
				want = append(want, "again")
				notes := strings.Join(req.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete policy")
				assert.NotContains(t, notes, "unrelated policy")
				assert.Equal(t, original, strings.Count(notes, "original policy"))
				assert.Equal(t, replacement, strings.Count(notes, "replacement policy"))
				assert.Equal(t, action == "unreadable", strings.Contains(notes, "Could not check task instructions"))
			}
		})
	}
}

// Leave the accepted inputs durable, but not their clear or their answer.
func TestPreparedContextRecoverUnansweredClear(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	defer close(gate)
	e := newEnv(t, fakellm.Reply{Text: "history"}, fakellm.Reply{Text: "canceled", Gate: gate}, fakellm.Reply{Text: "interrupted answer"}, fakellm.Reply{Text: "resumed"}, fakellm.Reply{Text: "followup"})
	cfg := preparedConfig(e)
	settings := e.settings().WithMode(approval.ModeWorkspace)
	s, ev := preparedSession(t, cfg, settings, "")
	send(t, s, ev, "old task")
	_, err := s.Submit("before marker")
	require.NoError(t, err)
	waitSeen(t, e.llm, 2)
	require.NoError(t, s.Clear())
	_, err = s.SteerNow("after marker")
	require.NoError(t, err)
	ev.finished()
	ev.idle()
	id := s.ID()
	require.NoError(t, s.Close())
	path := filepath.Join(e.StateDir, "sessions", id)
	raw, err := os.ReadFile(path + ".session.jsonl")
	require.NoError(t, err)
	answer := bytes.Index(raw, []byte("interrupted answer"))
	require.Positive(t, answer)
	cut := bytes.LastIndexByte(raw[:answer], '\n') + 1
	require.Contains(t, string(raw[:cut]), "after marker")
	require.Contains(t, string(raw[:cut]), "uah-context-v1:clear-")
	require.NoError(t, os.WriteFile(path+".session.jsonl", raw[:cut], 0o600))
	require.NoError(t, os.WriteFile(path+".compaction.jsonl", nil, 0o600))
	want := []string{"before marker", "after marker"}
	for _, task := range []string{"resume", "again"} {
		s, ev = preparedSession(t, cfg, settings, id)
		send(t, s, ev, task)
		require.NoError(t, s.Close())
		want = append(want, task)
		req := e.llm.Requests()
		require.Equal(t, want, req[len(req)-1].UserTexts)
	}
}

// The active response was canceled in the original run. Stop the
// journal after its live clear marker, before the queued steer and
// before the coordinator commits any replacement response.
func TestPreparedContextRecoverActiveClear(t *testing.T) {
	t.Parallel()

	for _, action := range []string{"unchanged", "changed", "created", "removed", "unreadable", "post-marker rule", "post-marker disable both", "second clear", "later path only", "case variant", "repeated alias", "replaced alias", "instructions off", "preparation off", "opted out at submit"} {
		t.Run(action, func(t *testing.T) {
			gate := make(chan struct{})
			defer close(gate)
			var again chan struct{}
			if action == "second clear" || action == "later path only" {
				again = make(chan struct{})
				defer close(again)
			}
			e := newEnv(t, fakellm.Reply{Text: "history"}, fakellm.Reply{Text: "canceled", Gate: gate}, fakellm.Reply{Text: "interrupted answer"}, fakellm.Reply{Text: "resumed", Gate: again}, fakellm.Reply{Text: "followup"}, fakellm.Reply{Text: "done"})
			cfg := preparedConfig(e)
			settings := e.settings().WithMode(approval.ModeWorkspace)
			ruleFile(t, e.Workspace, "docs/AGENTS.md", "obsolete docs policy")
			policy := ruleFile(t, e.Workspace, "api/AGENTS.md", "original API policy")
			if action == "created" {
				require.NoError(t, os.Remove(policy))
			}
			cfg.InstructionsOff = action == "opted out at submit"
			s, ev := preparedSession(t, cfg, settings, "")
			send(t, s, ev, "prior docs/file.md")
			task, steer := "inspect api/client/item.go", "another steer"
			if action == "case variant" || action == "repeated alias" || action == "replaced alias" {
				if _, err := os.Stat(filepath.Join(e.Workspace, "API")); os.IsNotExist(err) {
					t.Skip("case-sensitive filesystem")
				}
				task = "inspect API/client/item.go"
			}
			if action == "later path only" {
				task, steer = "initial task", "another steer api/client/item.go"
			}
			_, err := s.Submit(task)
			require.NoError(t, err)
			waitSeen(t, e.llm, 2)
			require.NoError(t, s.Clear())
			if strings.HasPrefix(action, "post-marker ") {
				ruleFile(t, e.Workspace, "api/AGENTS.md", "post-marker API policy")
			}
			_, err = s.SteerNow(steer)
			require.NoError(t, err)
			ev.finished()
			ev.idle()
			id := s.ID()
			require.NoError(t, s.Close())

			path := filepath.Join(e.StateDir, "sessions", id)
			raw, err := os.ReadFile(path + ".session.jsonl")
			require.NoError(t, err)
			marker := bytes.Index(raw, []byte("uah-context-v1:clear-"))
			require.Positive(t, marker)
			if action != "opted out at submit" && action != "later path only" {
				require.True(t, bytes.HasPrefix(raw[marker:], []byte("uah-context-v1:clear-live-active-")))
			}
			cut := marker + bytes.IndexByte(raw[marker:], '\n') + 1
			require.Greater(t, cut, marker)
			require.NotContains(t, string(raw[:cut]), "another steer")
			want := []string{task}
			if strings.HasPrefix(action, "post-marker ") || action == "later path only" {
				answer := bytes.Index(raw, []byte("interrupted answer"))
				require.Greater(t, answer, cut)
				cut = bytes.LastIndexByte(raw[:answer], '\n') + 1
				require.Contains(t, string(raw[marker:cut]), "API policy")
				want = append(want, steer)
			}
			require.NoError(t, os.WriteFile(path+".session.jsonl", raw[:cut], 0o600))
			require.NoError(t, os.WriteFile(path+".compaction.jsonl", nil, 0o600))
			cfg.InstructionsOff = action == "instructions off" || action == "post-marker disable both"
			cfg.ContextPreparation = action != "preparation off" && action != "post-marker disable both"
			switch action {
			case "changed", "created":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "current API policy")
			case "unreadable", "case variant", "repeated alias", "post-marker rule":
				ruleFile(t, e.Workspace, "api/AGENTS.md", "\xff")
			case "replaced alias":
				require.NoError(t, os.Rename(filepath.Dir(policy), filepath.Join(e.Workspace, "parked")))
				ruleFile(t, e.Workspace, "API/AGENTS.md", "\xff")
			case "removed":
				require.NoError(t, os.Remove(policy))
			}
			for _, prompt := range []string{"resume", "again"} {
				s, ev = preparedSession(t, cfg, settings, id)
				if action == "repeated alias" && prompt == "resume" {
					prompt = "resume api/main.go"
				}
				if again != nil && prompt == "resume" {
					_, err = s.Submit(prompt)
					require.NoError(t, err)
					waitSeen(t, e.llm, 4)
					require.NoError(t, s.Clear())
					_, err = s.SteerNow("replaced")
					require.NoError(t, err)
					ev.finished()
					ev.idle()
					want = append(want, prompt)
					prompt = "replaced"
				} else {
					send(t, s, ev, prompt)
				}
				require.NoError(t, s.Close())
				reqs := e.llm.Requests()
				last := reqs[len(reqs)-1]
				want = append(want, prompt)
				require.Equal(t, want, last.UserTexts)
				notes := strings.Join(last.DeveloperTexts, "\n")
				assert.NotContains(t, notes, "obsolete docs policy")
				if action == "post-marker disable both" {
					assert.Greater(t, strings.LastIndex(notes, contextprep.WithdrawRules()), strings.Index(notes, "post-marker API policy"))
					continue
				}
				check := func(text string, present bool) {
					t.Helper()
					count := 0
					if present {
						count++
					}
					assert.Equal(t, count, strings.Count(notes, text), "%s %s", prompt, text)
				}
				unreadable := action == "unreadable" || action == "case variant" || action == "repeated alias"
				check("original API policy", action == "unchanged" || unreadable || again != nil)
				check("current API policy", action == "changed" || action == "created")
				check("post-marker API policy", action == "post-marker rule")
				check("Could not check task instructions", unreadable || action == "post-marker rule" || action == "replaced alias")
			}
		})
	}
}
