package mcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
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

// A late 401 for a request using token A must not invalidate token B.
// A rejection of B itself still requires another login.
func TestLoginRejectionDuringRefresh(t *testing.T) {
	for _, order := range []string{"before", "after", "during stalled refresh"} {
		t.Run(order, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			defer unblock()
			endpoint := newRecorder(t, false, func(w http.ResponseWriter, _ *http.Request) {
				close(entered)
				<-release
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"access_token":"fresh","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`)
			})
			store := &FileStore{Path: filepath.Join(t.TempDir(), "login.json")}
			c := Credentials{ServerName: "remote", ServerURL: endpoint.URL, ClientID: "test", TokenURL: endpoint.URL + "/token",
				AccessToken: "original", RefreshToken: "initial", ExpiresAt: time.Now().Add(-time.Hour).UnixMilli()}
			require.NoError(t, store.Save(c))
			a := newStoredAuth(c.ServerName, c.ServerURL, Options{Credentials: store, Logger: discard})
			source, err := a.TokenSource(t.Context())
			require.NoError(t, err)
			reject := func(token string) {
				t.Helper()
				req := httptest.NewRequest(http.MethodPost, endpoint.URL, nil)
				req.Header.Set("Authorization", "Bearer "+token)
				resp := &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody, Header: http.Header{"Www-Authenticate": {`Bearer realm="fixture"`}}}
				require.ErrorIs(t, a.Authorize(t.Context(), req, resp), ErrNeedsLogin)
			}
			if order != "after" {
				reject("original")
			}
			done := make(chan error, 1)
			go func() {
				_, err := source.Token()
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("refresh did not start")
			}
			if order == "during stalled refresh" {
				c.AccessToken = "external"
				c.ExpiresAt = time.Now().Add(time.Hour).UnixMilli()
				require.NoError(t, store.Save(c))
				checked := make(chan bool, 1)
				go func() { checked <- a.loginChanged() }()
				select {
				case changed := <-checked:
					require.True(t, changed)
				case <-time.After(2 * time.Second):
					t.Error("checking the new login waited on a blocked refresh")
				}
			}
			unblock()
			require.NoError(t, <-done)
			if order == "after" {
				reject("original")
			}
			require.True(t, a.loginChanged(), "a fresh request can use the replacement")
			if order != "during stalled refresh" {
				reject("fresh")
				reject("original") // another delayed failure cannot revive a rejected token
				require.False(t, a.loginChanged(), "the latest login was also rejected")
			}
		})
	}
}

type checkingSave struct {
	CredentialStore
	check func()
}

func (s checkingSave) Replace(old, next Credentials) (bool, error) {
	replaced, err := s.CredentialStore.Replace(old, next)
	s.check()

	return replaced, err
}

func TestLoginCheckDuringSave(t *testing.T) {
	t.Parallel()
	store := &checkingSave{CredentialStore: &FileStore{Path: filepath.Join(t.TempDir(), "login.json")}}
	c := Credentials{ServerName: "remote", ServerURL: "https://example.invalid", AccessToken: "unchanged"}
	require.NoError(t, store.CredentialStore.Save(c))
	a := newStoredAuth(c.ServerName, c.ServerURL, Options{Credentials: store, Logger: discard})
	src, err := a.TokenSource(t.Context())
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, c.ServerURL, nil)
	req.Header.Set("Authorization", "Bearer unchanged")
	a.source.reject(req)
	tok := c.Token()
	tok.Expiry = time.Now().Add(time.Hour)
	a.source.base = oauth2.StaticTokenSource(tok)

	// The store now exposes the new expiry, but Save has not yet returned.
	// A reader must not be able to compare it to the old snapshot.
	checked := false
	store.check = func() {
		checked = true
		if a.source.mu.TryLock() {
			a.source.mu.Unlock()
			require.False(t, a.loginChanged(), "a partial save looked like a new login")
		}
	}
	_, err = src.Token()
	require.NoError(t, err)
	require.True(t, checked)
	require.False(t, a.loginChanged(), "extending the refused token during a local refresh is not a new login")
}
