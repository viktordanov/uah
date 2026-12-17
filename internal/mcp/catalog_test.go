package mcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/mcp"
)

// Even with many blocked initializations only one grace period elapses.
// Timing the failure path with a deadline also bounds the test if a wait
// accidentally becomes indefinite.
func TestRunCatalogSharesGrace(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
			http.Error(w, "unavailable", http.StatusBadRequest)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	defer close(release)
	cfg := map[string]mcp.ServerConfig{"fast": stdio(t)}
	want := map[string]bool{"fast": false}
	var slow []string
	for i := range 8 {
		name := fmt.Sprintf("slow%d", i)
		cfg[name] = mcp.ServerConfig{URL: srv.URL}
		want[name] = false
		slow = append(slow, name)
	}
	m := newManager(t, cfg)
	_, err := m.RunCatalog(t.Context(), map[string]bool{"fast": true})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	got, err := m.RunCatalog(ctx, want)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 240*time.Millisecond)
	assert.Equal(t, slow, got.Pending)
	assert.Equal(t, []string{"fast"}, got.Ready)
	assert.Contains(t, names(got.Tools), "mcp__fast__echo")

	wait, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer stop()
	_, err = m.RunCatalog(wait, map[string]bool{"slow0": true})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NoError(t, m.Close())
	_, err = m.RunCatalog(t.Context(), want)
	require.ErrorIs(t, err, mcp.ErrClosed)
}

func TestRunCatalogRequiredOnlyInScope(t *testing.T) {
	t.Parallel()
	url, opened := countingServer(t)
	m := newManager(t, map[string]mcp.ServerConfig{
		"remote": {URL: url}, "broken": {Command: "/nonexistent/mcp-server", Required: true},
	})
	empty, err := m.RunCatalog(t.Context(), nil)
	require.NoError(t, err)
	assert.Empty(t, empty.Tools)
	got, err := m.RunCatalog(t.Context(), map[string]bool{"remote": true})
	require.NoError(t, err)
	assert.Equal(t, []string{"mcp__remote__ping"}, names(got.Tools))
	_, err = m.RunCatalog(t.Context(), map[string]bool{"broken": false})
	require.ErrorContains(t, err, "the required MCP server broken failed to start")
	assert.Equal(t, int64(1), opened.Load())
	assert.Len(t, m.Started(t.Context()), 2, "diagnostics still get a complete report")
}

func TestRunCatalogWaitsForRequiredAndExplicitRestart(t *testing.T) {
	t.Parallel()
	cfg := stdio(t)
	cfg.Env["MCPSERVER_START_DELAY"] = "450ms"
	required := cfg
	required.Required = true
	m := newManager(t, map[string]mcp.ServerConfig{"required": required, "chosen": cfg})
	want := map[string]bool{"required": false, "chosen": true}
	before, err := m.RunCatalog(t.Context(), want)
	require.NoError(t, err)
	require.Equal(t, []string{"chosen", "required"}, before.Ready)
	_, err = m.Call(t.Context(), "chosen", "crash", nil)
	require.Error(t, err)
	require.Eventually(t, func() bool {
		return m.Status()[0].State == mcp.StateRestarting
	}, 5*time.Second, 10*time.Millisecond)
	partial, err := m.RunCatalog(t.Context(), map[string]bool{"chosen": false})
	require.NoError(t, err)
	assert.Equal(t, []string{"chosen"}, partial.Pending)
	assert.Empty(t, partial.Tools)
	after, err := m.RunCatalog(t.Context(), want)
	require.NoError(t, err)
	assert.Equal(t, before, after, "a named server waits through backoff and discovery")
}

// The same exposed name can denote a different raw tool in a later
// catalog. Approving the first run's tool must never approve the second.
func TestRunCatalogApprovalKeepsIdentity(t *testing.T) {
	t.Parallel()
	url, opened := countingServer(t)
	m := newManager(t, map[string]mcp.ServerConfig{
		"a.b": {URL: url, DefaultToolsApprovalMode: mcp.ApprovalPrompt},
		"a-b": {URL: url, DefaultToolsApprovalMode: mcp.ApprovalWrites},
	})
	first, err := m.RunCatalog(t.Context(), map[string]bool{"a.b": true})
	require.NoError(t, err)
	require.Len(t, first.Tools, 1)
	assert.Equal(t, int64(1), opened.Load(), "the hidden server was not contacted")
	second, err := m.RunCatalog(t.Context(), map[string]bool{"a.b": true, "a-b": true})
	require.NoError(t, err)
	require.Len(t, second.Tools, 2)
	original, other := first.Tools[0], second.Tools[0]
	require.Equal(t, original.Name, other.Name)
	require.NotEqual(t, original.Server, other.Server)
	mode, ok := m.ToolApproval(original)
	require.True(t, ok)
	assert.Equal(t, mcp.ApprovalPrompt, mode)
	require.NoError(t, m.AlwaysAllow(original))
	mode, ok = m.ToolApproval(other)
	require.True(t, ok)
	assert.Equal(t, mcp.ApprovalWrites, mode)
	mode, ok = m.ToolApproval(second.Tools[1])
	require.True(t, ok)
	assert.Equal(t, mcp.ApprovalApprove, mode)
}

// A first submission can mention a resource before the background
// starter gets scheduled. The read should wait only for that server.
func TestReadResourceBeforeFirstRun(t *testing.T) {
	t.Parallel()
	url, opened := countingServer(t)
	m := newManager(t, map[string]mcp.ServerConfig{"docs": stdio(t), "other": {URL: url}})
	_, got, err := m.ReadResource(t.Context(), "docs", "test://greeting")
	require.NoError(t, err)
	require.Len(t, got.Contents, 1)
	assert.Equal(t, "hello from the resource", got.Contents[0].Text)
	assert.Zero(t, opened.Load())
}

func TestRunCatalogExplicitRequestsStayDirect(t *testing.T) {
	t.Parallel()
	url, _ := countingServer(t)
	servers := map[string]mcp.ServerConfig{"docs": {URL: url}, "other": {URL: url}}
	m, err := mcp.NewManager(servers, mcp.Options{Workspace: t.TempDir(), SearchServers: []string{"docs", "absent"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	_, err = m.Tools(t.Context())
	require.NoError(t, err)
	first, err := m.RunCatalog(t.Context(), map[string]bool{"docs": false, "other": false})
	require.NoError(t, err)
	require.Len(t, first.Tools, 2)
	require.True(t, first.Tools[0].Deferred)
	require.False(t, first.Tools[1].Deferred)
	next, err := m.RunCatalog(t.Context(), map[string]bool{"docs": true})
	require.NoError(t, err)
	require.Len(t, next.Tools, 1)
	require.False(t, next.Tools[0].Deferred)
	require.True(t, first.Tools[0].Deferred, "the prior run must keep its own snapshot")
}
