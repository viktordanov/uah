package embedded

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/tool"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/approval"
	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/sandbox"
	"github.com/viktordanov/uah/testing/fakellm"
)

// The response reaches Done when selecting on the reserved batch.
// Release it only after its first permission candidate has been built.
type withdrawalWait struct {
	context.Context
	entered func()
}

func (w withdrawalWait) Done() <-chan struct{} {
	w.entered()

	return w.Context.Done()
}

func TestPreparedContextOverflowCandidate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		tools     bool
		withdraw  bool
		overflows bool
	}{
		{name: "correction grows", overflows: true},
		{name: "bash grows", tools: true, overflows: true},
		{name: "unknown resumed tools", tools: true, overflows: true},
		{name: "same reported tools", tools: true},
		{name: "bash shrinks", tools: true},
		{name: "exact fit"},
		{name: "no compaction failure"},
		{name: "withdraw then grow", withdraw: true, overflows: true},
		{name: "withdraw then shrink", withdraw: true},
		{name: "withdraw then grant", tools: true, withdraw: true, overflows: true},
		{name: "withdraw then bash", tools: true, withdraw: true, overflows: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			srv := fakellm.New(t, fakellm.Reply{Text: "done"})
			client, err := newClient("openai", remoteHTTPClient(nil, 0), ClientConfig{MaxAttempts: 1}, responsesapi.Config{
				Endpoint: srv.URL + "/responses", Headers: map[string][]string{headerContentType: {contentJSON}},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
			require.NoError(t, err)
			root := t.TempDir()
			getenv := func(string) string { return "" }
			w := wiring{e: New(Config{Getenv: getenv}), getenv: getenv, mode: &modeCell{mode: approval.ModeWorkspace}}
			w.l.SessionsDir = t.TempDir()
			req := llm.Request{Model: llm.Model{ID: "m"}, Input: []llm.Item{
				{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleSystem, Text: "system"}},
				{Type: llm.ItemMessage, Data: llm.Message{Role: llm.RoleUser, Text: "task"}},
			}}
			if tc.tools {
				w.e.cfg.Sandbox = &sandbox.Policy{Workspace: root}
				w.grants = sandbox.NewGrants(root, nil)
				w.bash = &llm.Tool{Type: llm.ToolFunction, Name: tool.BashName, Description: "Shell", Parameters: map[string]any{"type": "object", "properties": map[string]any{}}}
				req.Tools = []llm.Tool{*w.bash}
				if tc.name == "bash shrinks" {
					req.Tools[0].Description += strings.Repeat("obsolete roots", 128)
				}
			} else {
				w.prepared = &preparedState{}
				w.prepared.modes.remember(permissionState{mode: approval.ModeReadOnly}, nil)
			}
			render := w.permissionRequest(core.Request{SessionID: "s", Workspace: root})
			c := &compactor{ctx: ctx, next: sw, failed: errors.New("compaction failed")}
			size := func(r llm.Request) int64 {
				return (compaction.Estimator{Model: "m", Tools: compaction.ToolTokens(r.Tools)}).Request(r.Input)
			}
			c.window = size(req)
			switch tc.name {
			case "unknown resumed tools", "same reported tools":
				c.toolsKnown, c.toolTokens = true, 1
				if tc.name == "same reported tools" {
					c.toolKey = toolsKey(render(ctx, req).Tools)
				}
			case "exact fit", "bash shrinks":
				c.window = size(render(ctx, req))
			case "withdraw then grant", "withdraw then bash":
				if tc.name == "withdraw then grant" {
					// A temporary directory may already be writable. Even then
					// the changed grant version refreshes permission guidance.
					w.prepared = &preparedState{}
					w.prepared.modes.remember(permissionState{mode: approval.ModeWorkspace}, nil)
				} else {
					w.mode.set(approval.ModeReadOnly)
				}
				req = render(ctx, req)
				c.window = size(req)
			case "withdraw then grow":
				w.mode.set(approval.ModeReadOnly)
			case "no compaction failure":
				c.failed = nil
			}
			var calls atomic.Int32
			var sizes []int64
			sw.permissions = func(ctx context.Context, model llm.Request) llm.Request {
				out := render(ctx, model)
				sizes = append(sizes, size(out))
				calls.Add(1)

				return out
			}
			entered := make(chan struct{})
			var run context.Context = ctx
			if tc.withdraw {
				require.True(t, c.reserveAfterTool([]core.UserInput{{ID: "held"}}))
				run = withdrawalWait{ctx, sync.OnceFunc(func() { close(entered) })}
			}
			done := make(chan error, 1)
			go func() {
				_, err := c.Respond(run, req, llm.RequestOptions{})
				done <- err
			}()
			if tc.withdraw {
				select {
				case <-entered:
				case <-ctx.Done():
					t.Fatal("request did not wait for the pending batch")
				}
				require.Equal(t, int32(1), calls.Load())
				switch tc.name {
				case "withdraw then grant":
					require.True(t, w.grants.Add(sandbox.ResolvePath(t.TempDir()), sandbox.GrantApproved))
				case "withdraw then grow", "withdraw then bash":
					w.mode.set(approval.ModeWorkspace)
				default:
					w.mode.set(approval.ModeReadOnly)
				}
				c.withdrawAfterTool("held")
			}
			err = <-done
			if tc.withdraw {
				require.Len(t, sizes, 2)
				require.Equal(t, !tc.overflows, sizes[0] > c.window, "first candidate")
				require.Equal(t, tc.overflows, sizes[1] > c.window, "replacement candidate")
			}
			if tc.overflows {
				require.ErrorIs(t, err, errTooLarge)
				require.ErrorIs(t, err, c.failed)
				require.Empty(t, srv.Requests())
			} else {
				require.NoError(t, err)
				require.Len(t, srv.Requests(), 1)
				if tc.name == "withdraw then shrink" {
					require.Empty(t, srv.Requests()[0].DeveloperTexts)
				}
			}
			expected := int32(1)
			if tc.withdraw {
				expected++
			}
			require.Equal(t, expected, calls.Load(), "one render per candidate")
			require.Zero(t, c.afterTool.active)
		})
	}
}
