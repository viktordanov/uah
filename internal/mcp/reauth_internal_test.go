package mcp

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOwnRefreshIsNotANewLogin(t *testing.T) {
	t.Parallel()
	token := newRecorder(t, false, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":1}`)
	})
	store := &FileStore{Path: filepath.Join(t.TempDir(), "login.json")}
	c := Credentials{ServerName: "remote", ServerURL: token.URL, ClientID: "test", TokenURL: token.URL + "/token",
		AccessToken: "old", RefreshToken: "initial", ExpiresAt: time.Now().Add(-time.Hour).UnixMilli()}
	require.NoError(t, store.Save(c))
	auth := newStoredAuth(c.ServerName, c.ServerURL, Options{Credentials: store, Logger: discard})
	source, err := auth.TokenSource(t.Context())
	require.NoError(t, err)
	tok, err := source.Token()
	require.NoError(t, err)
	require.Equal(t, "rotated", tok.RefreshToken)
	require.False(t, auth.loginChanged(), "a rejected refresh should not reconnect with the same login")
	c.AccessToken = "other"
	c.ExpiresAt = time.Now().Add(time.Hour).UnixMilli()
	require.NoError(t, store.Save(c))
	require.True(t, auth.loginChanged())

	// The old session can still refresh while the new login connects.
	token.handle(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"late","token_type":"Bearer","expires_in":3600}`)
	})
	_, err = source.Token()
	require.NoError(t, err)
	saved, err := store.Load(c.ServerName, c.ServerURL)
	require.NoError(t, err)
	require.Equal(t, "other", saved.AccessToken, "the older connection must not overwrite the new login")
}

func TestLoginExpiresWithoutRefreshToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &FileStore{Path: filepath.Join(t.TempDir(), "login.json")}
		c := Credentials{ServerName: "remote", ServerURL: "https://example.invalid", AccessToken: "fixed", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
		require.NoError(t, store.Save(c))
		auth := newStoredAuth(c.ServerName, c.ServerURL, Options{Credentials: store, Logger: discard})
		source, err := auth.TokenSource(t.Context())
		require.NoError(t, err)
		_, err = source.Token()
		require.NoError(t, err)
		time.Sleep(2 * time.Hour)
		_, err = source.Token()
		require.ErrorIs(t, err, ErrNeedsLogin)
		require.False(t, auth.loginChanged())
		c.ExpiresAt = time.Now().Add(time.Hour).UnixMilli()
		require.NoError(t, store.Save(c))
		require.True(t, auth.loginChanged(), "a login can renew the same token")
	})
}

type slowLoginStore struct {
	CredentialStore
	loads atomic.Int32
	gate  chan struct{}
}

func (s *slowLoginStore) Load(string, string) (Credentials, error) {
	s.loads.Add(1)
	<-s.gate

	return Credentials{}, ErrNoCredentials
}

func TestRequestsShareLoginCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &slowLoginStore{gate: make(chan struct{})}
		opts := Options{Credentials: store, Logger: discard}
		s := &server{name: "remote", state: StateNeedsLogin, err: &LoginError{Server: "remote"}, auth: newStoredAuth("remote", "https://example.invalid", opts)}
		m := &Manager{ctx: t.Context(), opts: opts, servers: map[string]*server{"remote": s}}
		call := func(ctx context.Context) <-chan error {
			result := make(chan error, 1)
			go func() {
				_, err := m.Call(ctx, "remote", "whoami", nil)
				result <- err
			}()

			return result
		}
		first := call(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		second := call(ctx)
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-second, context.Canceled)
		require.EqualValues(t, 1, store.loads.Load())
		close(store.gate)
		require.ErrorIs(t, <-first, ErrNeedsLogin)
		require.EqualValues(t, 1, store.loads.Load(), "no loop on unchanged login")

		// Closing the manager wakes a caller even if the store has not returned.
		store.gate = make(chan struct{})
		pending := call(t.Context())
		synctest.Wait()
		require.NoError(t, m.Close())
		require.ErrorContains(t, <-pending, "not running")
		close(store.gate)
	})
}
