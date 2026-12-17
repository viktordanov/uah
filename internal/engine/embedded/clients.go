package embedded

// The runtime builds the Responses configuration. UAH supplies the
// transport, login refresh, run state and model-specific policy. The wire
// requests are compared with the standalone clients in TestClients_MatchTheRunner.

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/clients"
	"github.com/viktordanov/uah-core/harness/llm/clients/openaicodex"
	"github.com/viktordanov/uah-core/harness/llm/provider"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/primitives"

	"github.com/viktordanov/uah/internal/engine/codexauth"
)

const (
	headerContentType = "Content-Type"
	contentJSON       = "application/json"
)

// remoteHTTPClient is primitives.NewRemoteClient's HTTP client over the
// model transport.
func remoteHTTPClient(ts *transports, headerTimeout time.Duration) *http.Client {
	return &http.Client{Transport: callTransport{base: ts.get(headerTimeout)}}
}

// headerTimeout is responseHeaderTimeout, or none for a loopback server,
// which may take long to load its model.
func headerTimeout(baseURL string) time.Duration {
	if u, err := url.Parse(baseURL); err == nil && loopback(u.Hostname()) {
		return 0
	}

	return responseHeaderTimeout
}

// codexHTTPClient is openaicodex.NewClient's HTTP client over the model
// transport, never forwarding subscription credentials through redirects.
// Under the observing transport, the login sets the credentials on each
// attempt and renews them after a 401 (codexauth.Login.Transport), where
// the runner's client sends the token it read once. Bodies go out
// compressed, and each request of the run carries the backend's turn
// state, as Codex sends them (compress.go, turnstate.go); with the
// session's socket, its turn requests go over the WebSocket (socket.go).
func codexHTTPClient(c ClientConfig, login *codexauth.Login, baseURL string) *http.Client {
	turnState := c.turnState
	if turnState == nil {
		turnState = new(atomic.Pointer[string])
	}
	var wire http.RoundTripper = c.transports.get(headerTimeout(baseURL))
	if !c.side {
		// Avoid replaying a side question on a 400 or changing the
		// compression setting of the main conversation.
		wire = zstdTransport{base: wire}
		if c.socket != nil {
			wire = turnSocket{ws: c.socket, http: wire}
		}
	}
	base := login.Transport(wire)

	return &http.Client{
		Transport:     callTransport{base: turnStateTransport{base: base, state: turnState}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// newClient builds a Responses client over hc with the attempt limit, for
// priority processing service_tier "priority", and for effort ultra and
// persistent the reasoning field as the runner's encoder writes it for the
// other efforts.
func newClient(name string, hc *http.Client, c ClientConfig, config responsesapi.Config) (*clients.ResponsesClient, error) {
	if c.side {
		hc.Transport = sideTransport{base: hc.Transport}
	}
	remote := primitives.NewRemoteClientWithHTTPClient(hc)
	config.MaxAttempts = &c.MaxAttempts
	config.InputCache = c.inputs
	config.Extensions = maps.Clone(config.Extensions)
	if config.Extensions == nil {
		config.Extensions = map[string]jsontext.Value{}
	}
	switch c.ServiceTier {
	case "ultrafast":
		config.Extensions["service_tier"] = jsontext.Value(`"ultrafast"`)
	case tierPriority:
		config.Extensions["service_tier"] = jsontext.Value(`"priority"`)
	}
	switch {
	case c.Ultra:
		config.Extensions["reasoning"] = jsontext.Value(`{"effort":"ultra","summary":"auto"}`)
	case c.Persistent:
		// Codex keeps "persistent" in its settings and sends "disabled"
		// (resolve_reasoning_effort, protocol/src/openai_models/reasoning_effort.rs).
		config.Extensions["reasoning"] = jsontext.Value(`{"effort":"disabled","summary":"auto"}`)
	}

	return clients.OpenResponses(name, remote, config)
}

func responsesClient(name string, c ClientConfig) (Client, error) {
	config, err := clients.ResponsesConfig(name, c.APIKey, c.BaseURL)
	if err != nil {
		return nil, err
	}
	if name == provider.OpenRouter && c.side {
		// A side conversation never shares the main session's cache hints.
		config.Extensions = nil
		config.CacheKeyPlacement = responsesapi.CacheKeyPlacement{}
	}
	timeout := headerTimeout(config.Endpoint)
	if name == provider.Ollama {
		timeout = 0
	}
	client, err := newClient(name, remoteHTTPClient(c.transports, timeout), c, config)
	if err != nil {
		return nil, err
	}

	return client, nil
}

// codexClient is the openai-codex client: ChatGPT subscription credentials
// from the environment or Codex's auth file, which it refreshes.
func codexClient(c ClientConfig) (Client, error) {
	login, err := codexauth.Open(c.Getenv)
	if err != nil {
		return nil, err // the provider wraps it
	}
	baseURL, err := openaicodex.ValidateBaseURL(c.BaseURL)
	if err != nil {
		return nil, err
	}
	if c.MaxAttempts <= 0 {
		return nil, errors.New("max attempts must be positive")
	}
	if _, err := login.Check(); err != nil {
		return nil, err // the provider wraps it
	}
	ra, err := newClient(provider.Codex, codexHTTPClient(c, login, baseURL), c, responsesapi.Config{
		Endpoint: baseURL + "/responses",
		Headers: map[string][]string{
			headerContentType: {contentJSON},
			"originator":      {"uah-core"},
			"User-Agent":      {"uah-core"},
		},
		CacheKeyPlacement: responsesapi.CacheKeyPlacement{UsePromptCacheKeyField: true, Header: "session-id"},
	})
	if err != nil {
		return nil, err
	}

	return codexAdapter{ResponsesClient: ra, fromFile: login.FromFile()}, nil
}

// codexAdapter checks and explains as openaicodex.Client.Respond does. A
// 401 from a login uah refreshes, or a refresh the token endpoint refused,
// says to sign in again (codexauth.ErrLoginExpired).
type codexAdapter struct {
	*clients.ResponsesClient

	fromFile bool
}

func (a codexAdapter) Respond(ctx context.Context, req llm.Request, opts llm.RequestOptions) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err // as the runner's client
	}
	if req.Model.MaxOutputTokens != nil {
		return llm.Response{}, errors.New("codex does not support max_output_tokens")
	}
	resp, err := a.Adapter.Respond(ctx, req, opts)
	if errors.Is(err, codexauth.ErrLoginExpired) {
		return llm.Response{}, codexauth.ErrLoginExpired
	}
	if apiErr, ok := errors.AsType[*responsesapi.APIError](err); ok && apiErr.StatusCode == http.StatusUnauthorized {
		if a.fromFile {
			return llm.Response{}, fmt.Errorf("%w (%w)", codexauth.ErrLoginExpired, err)
		}

		return llm.Response{}, fmt.Errorf("codex credentials rejected; renew them externally and recreate the client: %w", err)
	}

	return resp, err // the coordinator wraps model errors
}
