package mcp_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/testing/oauthserver"
)

// Keep the active connection until the server rejects it. A login saved
// before rejection is just as usable as one saved afterwards.
func TestLoginBeforeRejection(t *testing.T) {
	t.Parallel()
	srv := oauthserver.New(t)
	cfg := mcp.ServerConfig{URL: srv.MCPURL()}
	store := &mcp.FileStore{Path: filepath.Join(t.TempDir(), "login.json")}
	login(t, cfg, store)
	m := oauthManager(t, cfg, store)
	require.Equal(t, mcp.StateReady, m.Started(t.Context())[0].State)

	srv.Revoke()
	login(t, cfg, store)
	_, err := m.Call(t.Context(), "remote", "whoami", nil)
	require.ErrorIs(t, err, mcp.ErrNeedsLogin, "the rejected action is never replayed")
	res, err := m.Call(t.Context(), "remote", "whoami", nil)
	require.NoError(t, err)
	require.Equal(t, "authorized", res.Text)
}

func TestRevokedRefreshNeedsLogin(t *testing.T) {
	t.Parallel()
	srv := oauthserver.New(t)
	cfg := mcp.ServerConfig{URL: srv.MCPURL()}
	store := &mcp.FileStore{Path: filepath.Join(t.TempDir(), "login.json")}
	login(t, cfg, store)
	c, err := store.Load("remote", cfg.URL)
	require.NoError(t, err)
	c.ExpiresAt = time.Now().Add(-time.Hour).UnixMilli()
	require.NoError(t, store.Save(c))
	srv.Revoke()
	m := oauthManager(t, cfg, store)
	require.Equal(t, mcp.StateNeedsLogin, m.Started(t.Context())[0].State)

	login(t, cfg, store)
	tools, err := m.Tools(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"mcp__remote__whoami"}, names(tools))
}

// The server forgets the HTTP session, then requires a new login on
// initialize. No tool request should reach it until a new call is made.
func TestLoginRequiredDuringSessionRenewal(t *testing.T) {
	t.Parallel()
	sw := &swapHandler{}
	sw.fresh()
	var expired atomic.Bool
	var challenges atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && expired.Load() && r.Header.Get("Mcp-Session-Id") == "" && r.Header.Get("Authorization") != "Bearer new" {
			challenges.Add(1)
			w.Header().Set("WWW-Authenticate", `Bearer realm="fixture"`)
			http.Error(w, "login needed", http.StatusUnauthorized)

			return
		}
		sw.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	store := &mcp.FileStore{Path: filepath.Join(t.TempDir(), "login.json")}
	save := func(token string) {
		t.Helper()
		require.NoError(t, store.Save(mcp.Credentials{
			ServerName: "remote", ServerURL: srv.URL, ClientID: "test", TokenURL: srv.URL + "/token", AccessToken: token,
		}))
	}
	save("old")
	m := oauthManager(t, mcp.ServerConfig{URL: srv.URL}, store)
	require.Equal(t, mcp.StateReady, m.Started(t.Context())[0].State)
	expired.Store(true)
	sw.fresh()
	_, err := m.Call(t.Context(), "remote", "ping", nil)
	require.ErrorIs(t, err, mcp.ErrNeedsLogin)
	require.Equal(t, mcp.StateNeedsLogin, m.Started(t.Context())[0].State)
	before := challenges.Load()
	require.Positive(t, before)
	_, err = m.Call(t.Context(), "remote", "ping", nil)
	require.ErrorIs(t, err, mcp.ErrNeedsLogin)
	require.Equal(t, before, challenges.Load(), "unchanged credentials must not cause another connection")

	save("new")
	res, err := m.Call(t.Context(), "remote", "ping", nil)
	require.NoError(t, err)
	require.Equal(t, "pong", res.Text)
}

// Expiring an HTTP session is not a crash. A renewal that wins the
// race with the watcher must not eventually exhaust its restart budget.
func TestRepeatedSessionRenewal(t *testing.T) {
	t.Parallel()
	sw := &swapHandler{}
	sw.fresh()
	srv := httptest.NewServer(sw)
	t.Cleanup(srv.Close)
	m := newManager(t, map[string]mcp.ServerConfig{"remote": {URL: srv.URL}})
	require.Equal(t, mcp.StateReady, m.Started(t.Context())[0].State)
	for range mcp.MaxRestarts + 2 {
		sw.fresh()
		res, err := m.Call(t.Context(), "remote", "ping", nil)
		require.NoError(t, err)
		require.Equal(t, "pong", res.Text)
	}
}
