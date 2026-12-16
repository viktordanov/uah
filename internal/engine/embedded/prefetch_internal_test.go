package embedded

import (
	"context"
	"encoding/json/jsontext"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/session"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/harness/tool"

	"github.com/viktordanov/uah/internal/toolpolicy"
)

// countingGate decides each call by its arguments and counts its
// decisions; "panic" panics and "wait" waits for ctx to end.
type countingGate struct {
	decided *atomic.Int32
}

func (g countingGate) Translate(tc tool.Context, call llm.ToolCall) tool.CallStatus {
	return g.decide(context.Background(), call)(tc)
}

func (countingGate) TranslateResult(callID string, _ tool.CallStatus, _ []operation.Operation) (llm.ToolResult, error) {
	return llm.ToolResult{CallID: callID}, nil
}

func (g countingGate) decide(ctx context.Context, call llm.ToolCall) submit {
	g.decided.Add(1)
	switch call.Arguments {
	case "panic":
		panic("boom")
	case "wait":
		<-ctx.Done()

		return refuse(tool.CallStatus{Error: "canceled"})
	}

	return refuse(tool.CallStatus{Error: "decided " + call.Arguments})
}

type gateRegistry struct {
	tool.Registry

	gate countingGate
}

func (r gateRegistry) Resolve(name string) (tool.Translator, bool) {
	if name == "gated" || name == "computer_use" || strings.HasPrefix(name, "mcp__") {
		return r.gate, true
	}

	return nil, false
}

func newTestPrefetcher(ctx context.Context) (*prefetcher, tool.Registry, *atomic.Int32) {
	var decided atomic.Int32
	r := gateRegistry{gate: countingGate{decided: &decided}}
	p := newPrefetcher(ctx, r, "s", true, nil, nil)

	return p, p.wrap(r), &decided
}

func storeResponse(p *prefetcher, calls ...llm.ToolCall) {
	var out []llm.Item
	for _, c := range calls {
		out = append(out, llm.Item{Type: llm.ItemToolCall, Data: c})
	}
	p.observe(session.ID("s"), sessionstore.Item{Kind: sessionstore.ItemModelResponse, Data: sessionstore.ModelResponse{Response: llm.Response{Output: out}}})
}

func translate(t *testing.T, r tool.Registry, call llm.ToolCall) string {
	t.Helper()
	tr, ok := r.Resolve(call.Name)
	require.True(t, ok)

	return tr.Translate(nil, call).Error
}

// TestPrefetcher_DecidesOnce pins that a stored response's gated calls are
// each decided once, before Translate, and that Translate takes that
// decision.
func TestPrefetcher_DecidesOnce(t *testing.T) {
	p, r, decided := newTestPrefetcher(t.Context())
	a, b := llm.ToolCall{CallID: "1", Name: "gated", Arguments: "a"}, llm.ToolCall{CallID: "2", Name: "gated", Arguments: "b"}
	storeResponse(p, a, b, llm.ToolCall{CallID: "3", Name: "other"})

	assert.Equal(t, "decided b", translate(t, r, b))
	assert.Equal(t, "decided a", translate(t, r, a))
	assert.Equal(t, int32(2), decided.Load())
}

// TestPrefetcher_FallsBack pins that a call no decision was started for,
// such as one a resumed session left untranslated, or one whose arguments
// differ from the stored call's, is decided in Translate.
func TestPrefetcher_FallsBack(t *testing.T) {
	p, r, decided := newTestPrefetcher(t.Context())

	assert.Equal(t, "decided a", translate(t, r, llm.ToolCall{CallID: "1", Name: "gated", Arguments: "a"}))
	assert.Equal(t, int32(1), decided.Load())

	storeResponse(p, llm.ToolCall{CallID: "2", Name: "gated", Arguments: "wait"})
	assert.Equal(t, "decided b", translate(t, r, llm.ToolCall{CallID: "2", Name: "gated", Arguments: "b"}))
	assert.Empty(t, p.pending, "the stale decision was dropped")
}

// TestPrefetcher_DropsStale pins that the next stored response cancels the
// decisions no Translate took, and that a panic refuses its call.
func TestPrefetcher_DropsStale(t *testing.T) {
	p, r, _ := newTestPrefetcher(t.Context())
	storeResponse(p, llm.ToolCall{CallID: "1", Name: "gated", Arguments: "wait"})
	stale := p.pending["1"]
	storeResponse(p, llm.ToolCall{CallID: "2", Name: "gated", Arguments: "panic"})

	<-stale.done
	assert.Equal(t, "canceled", stale.rest(nil).Error)
	assert.Contains(t, translate(t, r, llm.ToolCall{CallID: "2", Name: "gated", Arguments: "panic"}), "the approval of this call failed: boom")
}

// TestPrefetcher_StopEndsDecisions pins that ending the prefetcher's
// context, as an interrupt does, ends the decisions in progress.
func TestPrefetcher_StopEndsDecisions(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	p, r, _ := newTestPrefetcher(ctx)
	call := llm.ToolCall{CallID: "1", Name: "gated", Arguments: "wait"}
	storeResponse(p, call)

	stop()
	assert.Equal(t, "canceled", translate(t, r, call))
}

func TestPrefetcherRestoredDesktop(t *testing.T) {
	var decisions atomic.Int32
	registry := gateRegistry{gate: countingGate{decided: &decisions}}
	restored := []operation.Operation{{ID: "image", Status: operation.StatusAwaiting}, {ID: "finished", Status: operation.StatusCompleted}}
	p := newPrefetcher(t.Context(), registry, "s", true, restored, nil)
	turn := sessionstore.Item{Kind: sessionstore.ItemTurn}
	p.observe("s", turn)
	p.observe("s", sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: sessionstore.ToolCallStatus{Operations: []operation.Operation{{ID: "image", Status: operation.StatusCompleted}}}})
	call := llm.ToolCall{CallID: "1", Name: "computer_use", Arguments: "list"}
	storeResponse(p, call)
	assert.Contains(t, translate(t, p.wrap(registry), call), "No desktop action was sent")
	p.observe("s", turn)
	call.CallID = "2"
	storeResponse(p, call)
	assert.Equal(t, "decided list", translate(t, p.wrap(registry), call))
	assert.Equal(t, int32(1), decisions.Load())
}

func TestPrefetcherScriptedDesktop(t *testing.T) {
	p, registry, decided := newTestPrefetcher(t.Context())
	turn := sessionstore.Item{Kind: sessionstore.ItemTurn}
	finish := p.beginScriptAction()
	p.observe("s", turn)
	require.True(t, p.holdRequest)
	p.steered = true
	p.observe("s", turn)
	require.False(t, p.holdRequest)
	finish()
	call := llm.ToolCall{CallID: "1", Name: "gated", Arguments: "after"}
	storeResponse(p, call)
	require.Contains(t, translate(t, registry, call), "pending desktop action")
	require.Zero(t, decided.Load())
	p.observe("s", turn)
	storeResponse(p, call)
	require.Equal(t, "decided after", translate(t, registry, call))
}

func TestPrefetcherScriptAfterTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, _ := newTestPrefetcher(t.Context())
		p.running["job"] = false
		for _, steer := range []bool{false, true} {
			p.steered = steer
			p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
			finish := p.beginScriptAction()
			done := make(chan bool, 1)
			go func() {
				hold, err := p.waitForScripts(t.Context())
				assert.NoError(t, err)
				done <- hold
			}()
			synctest.Wait()
			assert.Equal(t, steer, len(done) != 0, "only an explicit steer may interrupt consent")
			finish()
			require.False(t, <-done)
		}
	})
}

func TestPrefetcherScriptDuringAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, _ := newTestPrefetcher(t.Context())
		p.running["job"] = false
		p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
		client := &recordingClient{}
		sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
		require.NoError(t, err)
		c := &compactor{ctx: t.Context(), next: sw, settled: true}
		turn := make(chan struct{})
		c.afterTool.turn = turn
		done := make(chan error, 1)
		go func() {
			_, err := p.holdDesktop(c).Respond(t.Context(), llm.Request{Input: []llm.Item{{}}}, llm.RequestOptions{})
			done <- err
		}()
		synctest.Wait()
		finish := p.beginScriptAction()
		c.mu.Lock()
		c.afterTool.turn = nil
		close(turn)
		c.mu.Unlock()
		synctest.Wait()
		assert.Empty(t, client.reqs, "a script requested consent during the turn barrier")
		finish()
		require.NoError(t, <-done)
		require.Len(t, client.reqs, 1)
	})
}

func TestPrefetcherScriptAndClaimSerialize(t *testing.T) {
	p, _, _ := newTestPrefetcher(t.Context())
	ctx := context.WithValue(t.Context(), scriptGateKey{}, p)
	c := &compactor{scopes: &pendingScopes{}}
	// Pause inside the claim, after the last consent check. Starting
	// another script must still be excluded until admission is complete.
	c.scopes.mu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := c.claimResponse(ctx, func() error { return nil })
		done <- err
	}()
	assert.Eventually(t, func() bool {
		if !c.mu.TryLock() {
			return true
		}
		c.mu.Unlock()
		return false
	}, time.Second, time.Millisecond)
	if p.mu.TryLock() {
		p.mu.Unlock()
		t.Error("script admission was open during the response claim")
	}
	c.scopes.mu.Unlock()
	require.NoError(t, <-done)
}

func TestPrefetcherFinishedBeforeAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, _ := newTestPrefetcher(t.Context())
		p.running["job"] = false
		p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
		client := &recordingClient{}
		sw, err := newSwitcher("m", variant{}, 1, func(variant) (Client, error) { return client, nil })
		require.NoError(t, err)
		c := &compactor{ctx: t.Context(), next: sw, settled: true}
		c.afterTool.turn = make(chan struct{})
		r := &progressRequest{changed: make(chan struct{}), deadlines: map[marker]deadlineUpdate{
			{id: "job", n: 1}: {call: 1, output: []llm.ToolResultOutput{{Kind: llm.ToolResultText, Value: progressPayload}}},
		}}
		ctx := context.WithValue(t.Context(), progressRequestKey{}, r)
		done := make(chan error, 1)
		go func() {
			_, err := p.holdDesktop(c).Respond(ctx, llm.Request{Input: []llm.Item{{}}}, llm.RequestOptions{})
			done <- err
		}()
		synctest.Wait()
		finish := p.beginScriptAction()
		finish()
		close(r.changed)
		c.mu.Lock()
		close(c.afterTool.turn)
		c.afterTool.turn = nil
		c.mu.Unlock()
		require.NoError(t, <-done)
		require.Empty(t, client.reqs)
		require.True(t, r.skipped.Load())
	})
}

func TestPrefetcherSupersededDuringAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, _ := newTestPrefetcher(t.Context())
		p.running["job"] = false
		p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
		r := &progressRequest{changed: make(chan struct{})}
		ctx := context.WithValue(t.Context(), progressRequestKey{}, r)
		ctx = context.WithValue(ctx, scriptGateKey{}, p)
		c := &compactor{}
		c.afterTool.turn = make(chan struct{})
		done := make(chan error, 1)
		finish := p.beginScriptAction()
		go func() {
			_, err := c.claimResponse(ctx, func() error { return nil })
			done <- err
		}()
		synctest.Wait()
		close(r.changed)
		synctest.Wait()
		require.True(t, r.skipped.Load())
		finish()
		c.mu.Lock()
		close(c.afterTool.turn)
		c.afterTool.turn = nil
		c.mu.Unlock()
		require.ErrorIs(t, <-done, errDesktopHeld)
		require.Nil(t, c.afterTool.active)
	})
}

func TestPrefetcherScriptQuietRebuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, _ := newTestPrefetcher(t.Context())
		p.running["job"] = false
		finish := p.beginScriptAction()
		p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
		finish()
		ended := time.Now()
		time.Sleep(scriptQuiet / 3)
		p.observe("s", sessionstore.Item{Kind: sessionstore.ItemTurn})
		req := &progressRequest{deadlines: map[marker]deadlineUpdate{{id: "job"}: {}}}
		ctx := context.WithValue(t.Context(), progressRequestKey{}, req)
		hold, err := p.waitForScripts(ctx)
		require.NoError(t, err)
		require.False(t, hold)
		require.Equal(t, scriptQuiet/3, time.Since(ended), "deadline takes priority")
		hold, err = p.waitForScripts(t.Context())
		require.NoError(t, err)
		require.False(t, hold)
		require.Equal(t, scriptQuiet, time.Since(ended), "a completion waits only the remaining gap")
	})
}

func TestPrefetcherDesktopFinishesDuringInference(t *testing.T) {
	p, registry, decided := newTestPrefetcher(t.Context())
	spec, err := operation.NewRemoteJobSpec(operation.RemoteJobPlan{
		Type: mcpPlanType, Version: mcpPlanVersion, Data: jsontext.Value(`{"op":"computer_use"}`),
	})
	require.NoError(t, err)
	op := operation.Operation{ID: "desktop", Type: spec.Type, Version: spec.Version, MaxOutputLength: spec.MaxOutputLength, State: spec.State, Status: operation.StatusAwaiting}
	update := func() {
		p.observe("s", sessionstore.Item{Kind: sessionstore.ItemToolCallStatus, Data: sessionstore.ToolCallStatus{Operations: []operation.Operation{op}}})
	}
	update()
	update() // progress must not count an operation twice
	_, available := registry.Resolve("unavailable")
	require.False(t, available, "a pending desktop operation must not supply a missing translator during replay")
	turn := sessionstore.Item{Kind: sessionstore.ItemTurn}
	p.observe("s", turn)
	op.Status = operation.StatusCompleted
	update()
	update() // duplicate terminal evidence must not decrement twice
	call := llm.ToolCall{CallID: "1", Name: "gated", Arguments: "after"}
	storeResponse(p, call)
	assert.Contains(t, translate(t, registry, call), "pending desktop action")
	long := llm.ToolCall{CallID: "long", Name: "mcp__test__" + strings.Repeat("x", 53)}
	detail := translate(t, registry, long)
	require.LessOrEqual(t, len([]rune(detail)), 160, "ToolFinished truncates longer diagnostics")
	assert.True(t, strings.HasSuffix(detail, toolpolicy.Refused))
	_, available = registry.Resolve("unavailable")
	assert.False(t, available)
	p.observe("s", turn)
	call.CallID = "2"
	storeResponse(p, call)
	assert.Equal(t, "decided after", translate(t, registry, call))
	assert.Equal(t, int32(1), decided.Load())
}
