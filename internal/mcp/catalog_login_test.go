package mcp_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/mcp"
)

// Only this test's simulated MCP service and disposable login file are
// involved. The first request proves the old token was already loaded.
// Publish a new login before the server replies with its initial 401.
func loginDuringStartup(t *testing.T, required bool, delay time.Duration, holdRetry bool) (*mcp.Manager, func(), *atomic.Bool) {
	t.Helper()
	store := &mcp.FileStore{Path: filepath.Join(t.TempDir(), "synthetic.json")}
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	server.AddTool(&sdk.Tool{Name: "ping", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "pong"}}}, nil
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	var first atomic.Bool
	var url string
	save := func(token string) error {
		return store.Save(mcp.Credentials{ServerName: "remote", ServerURL: url, ClientID: "test", TokenURL: url + "/token", AccessToken: token})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blocked" {
			<-gate
			http.Error(w, "unavailable", http.StatusBadRequest)

			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer stale":
			if first.CompareAndSwap(false, true) {
				if err := save("new"); err != nil {
					t.Error(err)
				}
				time.Sleep(delay)
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="fixture"`)
			http.Error(w, "login needed", http.StatusUnauthorized)
		case "Bearer new":
			if holdRetry {
				<-gate
			}
			handler.ServeHTTP(w, r)
		default:
			http.Error(w, "unexpected token", http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	url = srv.URL
	require.NoError(t, save("stale"))
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"remote":    {URL: url, Required: required},
		"a-blocked": {URL: url + "/blocked"},
	}, mcp.Options{Credentials: store, Getenv: func(string) string { return "" }})
	require.NoError(t, err)
	t.Cleanup(func() { release(); _ = m.Close() })

	return m, release, &first
}

func TestRunCatalogPicksUpLoginDuringDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		required, explicit, blocked bool
	}{
		{name: "required", required: true},
		{name: "explicit", explicit: true},
		{name: "optional alongside a blocked server", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, release, first := loginDuringStartup(t, tc.required, 10*time.Millisecond, false)
			defer release()
			want := map[string]bool{"remote": tc.explicit}
			if tc.blocked {
				want["a-blocked"] = false
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			catalog, err := m.RunCatalog(ctx, want)
			require.NoError(t, err)
			require.True(t, first.Load())
			require.Empty(t, catalog.Failures)
			require.Equal(t, []string{"remote"}, catalog.Ready)
			require.Equal(t, []string{"mcp__remote__ping"}, names(catalog.Tools))
			if tc.blocked {
				require.Equal(t, []string{"a-blocked"}, catalog.Pending)
			}
		})
	}
}

func TestRunCatalogReconnectSharesInitialGrace(t *testing.T) {
	m, release, first := loginDuringStartup(t, false, 155*time.Millisecond, true)
	defer release()
	// Two separate grace periods would overrun the caller's deadline.
	ctx, cancel := context.WithTimeout(t.Context(), 360*time.Millisecond)
	defer cancel()
	partial, err := m.RunCatalog(ctx, map[string]bool{"remote": false})
	require.NoError(t, err)
	require.True(t, first.Load())
	require.Equal(t, []string{"remote"}, partial.Pending)
	require.Empty(t, partial.Failures)
	release()
	ready, err := m.RunCatalog(t.Context(), map[string]bool{"remote": true})
	require.NoError(t, err)
	require.Equal(t, []string{"remote"}, ready.Ready)
}
