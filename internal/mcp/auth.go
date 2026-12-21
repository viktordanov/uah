package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// AuthStatus is how uah authorizes to a server: Codex's McpAuthStatus.
type AuthStatus string

const (
	// AuthUnsupported: a stdio server, or an HTTP server that does not
	// advertise OAuth.
	AuthUnsupported AuthStatus = "unsupported"
	// AuthNotLoggedIn: the server wants OAuth and no usable login is stored.
	AuthNotLoggedIn AuthStatus = "not_logged_in"
	// AuthBearerToken: bearer_token_env_var or an Authorization header.
	AuthBearerToken AuthStatus = "bearer_token"
	// AuthOAuth: a stored OAuth login.
	AuthOAuth AuthStatus = "oauth"
)

// Text is Codex's display string.
func (a AuthStatus) Text() string {
	switch a {
	case AuthUnsupported:
		return "Unsupported"
	case AuthNotLoggedIn:
		return "Not logged in"
	case AuthBearerToken:
		return "Bearer token"
	case AuthOAuth:
		return "OAuth"
	}

	return "Unknown"
}

// ErrNeedsLogin marks a server that asked for OAuth without a usable login.
var ErrNeedsLogin = errors.New("not logged in")

// discoveryTimeout bounds OAuth discovery, as Codex's 5 s.
const discoveryTimeout = 5 * time.Second

// usesBearer reports whether the configuration authorizes with a token of
// its own, which OAuth never replaces.
func (c ServerConfig) usesBearer() bool {
	if c.BearerTokenEnvVar != "" {
		return true
	}
	for k := range c.HTTPHeaders {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	for k := range c.EnvHTTPHeaders {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}

	return false
}

// AuthStatusOf is the server's auth status without starting it, as `uah mcp
// list` shows it: the configuration, then a stored login, then OAuth
// discovery (bounded by 5 s).
func AuthStatusOf(ctx context.Context, name string, c ServerConfig, store CredentialStore, client *http.Client) AuthStatus {
	switch {
	case c.URL == "":
		return AuthUnsupported
	case c.usesBearer():
		return AuthBearerToken
	}
	if store != nil {
		if creds, err := store.Load(name, c.URL); err == nil && usable(creds) {
			return AuthOAuth
		}
	}
	if DiscoverOAuth(ctx, c.URL, client) {
		return AuthNotLoggedIn
	}

	return AuthUnsupported
}

// usable reports whether stored credentials can authorize: a token that
// has not expired, or a refresh token.
func usable(c Credentials) bool {
	return c.RefreshToken != "" || c.Token().Valid()
}

// DiscoverOAuth reports whether the server advertises OAuth: protected
// resource metadata (RFC 9728) at its well-known places, or authorization
// server metadata at its origin (the 2025-03-26 fallback). It gives up
// after 5 s, and follows redirects only within an origin.
func DiscoverOAuth(ctx context.Context, serverURL string, client *http.Client) bool {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	client = oauthClient(client)
	u, err := url.Parse(serverURL)
	if err != nil {
		return false
	}
	origin := &url.URL{Scheme: u.Scheme, Host: u.Host}
	pathMeta := *origin
	pathMeta.Path = "/.well-known/oauth-protected-resource/" + strings.TrimLeft(u.Path, "/")
	rootMeta := *origin
	rootMeta.Path = "/.well-known/oauth-protected-resource"
	for _, try := range []struct{ meta, resource string }{{pathMeta.String(), serverURL}, {rootMeta.String(), origin.String()}} {
		prm, err := oauthex.GetProtectedResourceMetadata(ctx, try.meta, try.resource, client)
		if err == nil && prm != nil && len(prm.AuthorizationServers) > 0 {
			return true
		}
	}
	asm, err := auth.GetAuthServerMetadata(ctx, origin.String(), client)

	return err == nil && asm != nil
}

// storedAuth is the SDK's OAuthHandler for a running server: it sends the
// stored token, refreshing it and saving the refreshed one, and turns a 401
// into ErrNeedsLogin. It never opens a browser: `uah mcp login` does that.
type storedAuth struct {
	name, url string
	store     CredentialStore
	client    *http.Client
	logger    *slog.Logger

	mu     sync.Mutex
	loaded bool
	source *saving
}

var _ auth.OAuthHandler = (*storedAuth)(nil)

func newStoredAuth(name, url string, opts Options) *storedAuth {
	return &storedAuth{name: name, url: url, store: opts.Credentials, client: oauthClient(opts.HTTPClient), logger: opts.Logger}
}

func (a *storedAuth) TokenSource(context.Context) (oauth2.TokenSource, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		a.loaded = true
		if creds, err := a.store.Load(a.name, a.url); err == nil && usable(creds) {
			a.source = savingSource(a.client, creds, a.store, a.logger) //nolint:contextcheck // the source outlives any request
		}
	}

	if a.source == nil {
		return nil, nil //nolint:nilnil // the SDK requires a nil source to send a request without a login
	}

	return a.source, nil
}

// loginChanged distinguishes another login from this connection's own
// refreshes. Compare against the last successful save, including expiry
// when a server extends the same token.
func (a *storedAuth) loginChanged() bool {
	a.mu.Lock()
	source := a.source
	a.mu.Unlock()
	// Read the store and the snapshot on the same side of a local save.
	if source != nil {
		source.mu.Lock()
		defer source.mu.Unlock()
	}
	c, err := a.store.Load(a.name, a.url)
	if err != nil || !usable(c) {
		return false
	}
	if source == nil {
		return true
	}

	return !sameLogin(c, source.creds) ||
		(source.rejection == olderLoginRejected && c.AccessToken == source.last.AccessToken)
}

func sameLogin(a, b Credentials) bool {
	return a.ClientID == b.ClientID && a.AccessToken == b.AccessToken && a.RefreshToken == b.RefreshToken && a.ExpiresAt == b.ExpiresAt
}

// Authorize is called on a 401, and on a 403 that asks for more scopes.
func (a *storedAuth) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	_ = resp.Body.Close()
	challenges, _ := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	if resp.StatusCode == http.StatusForbidden && challengeParam(challenges, "error") != "insufficient_scope" {
		return nil // retried once, then fails as the server answered
	}
	if challengeParam(challenges, "") == "" && !DiscoverOAuth(ctx, a.url, a.client) {
		return fmt.Errorf("the server answered %s and does not advertise OAuth", resp.Status)
	}

	a.mu.Lock()
	source := a.source
	a.mu.Unlock()
	if source != nil {
		source.reject(req)
	}

	return &LoginError{Server: a.name, Relogin: source != nil}
}

// LoginError is a server that needs `uah mcp login`, with Codex's message.
// It matches ErrNeedsLogin.
type LoginError struct {
	Server string
	// Relogin is set when a stored login was rejected.
	Relogin bool
}

func (e *LoginError) Error() string {
	if e.Relogin {
		return fmt.Sprintf("The %s MCP server requires OAuth reauthentication. Run `uah mcp login %s`.", e.Server, e.Server)
	}

	return fmt.Sprintf("The %s MCP server is not logged in. Run `uah mcp login %s`.", e.Server, e.Server)
}

func (*LoginError) Is(target error) bool { return target == ErrNeedsLogin }

// challengeParam returns a Bearer challenge's parameter; with key "", it
// returns "bearer" when there is a Bearer challenge at all.
func challengeParam(cs []oauthex.Challenge, key string) string {
	for _, c := range cs {
		if c.Scheme != "bearer" {
			continue
		}
		if key == "" {
			return c.Scheme
		}
		if v := c.Params[key]; v != "" {
			return v
		}
	}

	return ""
}

// savingSource refreshes the stored token through the oauth2 package and
// saves each new token back to the store, as Codex persists refreshed
// tokens.
func savingSource(client *http.Client, creds Credentials, store CredentialStore, logger *slog.Logger) *saving {
	cfg := &oauth2.Config{
		ClientID: creds.ClientID, ClientSecret: creds.ClientSecret, Scopes: creds.Scopes,
		Endpoint: oauth2.Endpoint{TokenURL: creds.TokenURL, AuthStyle: oauth2.AuthStyle(creds.AuthStyle)},
	}
	// The source outlives any request, so it refreshes on a context of its own.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
	token := creds.Token()

	return &saving{base: cfg.TokenSource(ctx, token), creds: creds, store: store, logger: logger, last: token}
}

type saving struct {
	base   oauth2.TokenSource
	store  CredentialStore
	logger *slog.Logger

	// Serialize refreshes and saves separately. A slow token endpoint
	// must not block a login check or the handling of an earlier 401.
	refresh   sync.Mutex
	mu        sync.Mutex  // pairs local store operations with the snapshot, never held over token requests
	creds     Credentials // last login loaded or saved
	last      *oauth2.Token
	rejection loginRejection
}

type loginRejection uint8

const (
	noLoginRejected loginRejection = iota
	olderLoginRejected
	currentLoginRejected
)

// Requests can complete out of order. A delayed rejection of the old
// token cannot invalidate the new one or undo a rejection of it.
func (s *saving) reject(req *http.Request) {
	sent, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case !ok || sent == s.last.AccessToken:
		s.rejection = currentLoginRejected
	case s.rejection == noLoginRejected:
		s.rejection = olderLoginRejected
	}
}

func (s *saving) Token() (*oauth2.Token, error) {
	s.refresh.Lock()
	defer s.refresh.Unlock()
	t, err := s.base.Token()
	if err != nil {
		if !usable(s.creds) {
			// A token that expired without a refresh token fails
			// locally, before the server can issue a 401.
			return nil, &LoginError{Server: s.creds.ServerName, Relogin: true}
		}

		return nil, err // the SDK checks for *oauth2.RetrieveError
	}
	if t != s.last { // Config.TokenSource reuses the token until refresh
		s.mu.Lock()
		if s.rejection == currentLoginRejected && s.last.AccessToken != t.AccessToken {
			s.rejection = olderLoginRejected
		}
		s.last = t
		err := s.saveRefresh(t)
		s.mu.Unlock()
		if err != nil { // the new token still works for this process
			s.logger.LogAttrs(context.Background(), slog.LevelWarn, "failed to save a refreshed MCP OAuth token",
				slog.String("server", s.creds.ServerName),
				slog.Any("err", err))
		}
	}

	return t, nil
}

// An old connection can finish refreshing after another login or logout.
// Recheck the store only on refresh, never on a normal authorized call.
// The caller holds both locks through publication of s.creds.
func (s *saving) saveRefresh(t *oauth2.Token) error {
	current, err := s.store.Load(s.creds.ServerName, s.creds.ServerURL)
	if errors.Is(err, ErrNoCredentials) {
		return nil
	}
	if err != nil {
		return err
	}
	if !sameLogin(current, s.creds) {
		return nil
	}
	next := s.creds.withToken(t)
	if err := s.store.Save(next); err != nil {
		return err
	}

	s.creds = next

	return nil
}
