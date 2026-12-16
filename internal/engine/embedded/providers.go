package embedded

import (
	"errors"
	"sync/atomic"

	"github.com/viktordanov/uah-core/harness/llm"
	"github.com/viktordanov/uah-core/harness/llm/clients"
	"github.com/viktordanov/uah-core/harness/llm/responsesapi"
	"github.com/viktordanov/uah-core/harness/primitives"
	"github.com/viktordanov/uah/internal/engine/codexauth"
)

// Client is a model client the engine can close.
type Client interface {
	llm.Adapter
	Close() error
}

// ClientConfig is what a provider needs to build a client.
type ClientConfig struct {
	APIKey      string
	BaseURL     string
	MaxAttempts int
	// ServiceTier is the processing tier sent independently of reasoning effort.
	ServiceTier string
	// Ultra sends reasoning effort ultra, and Persistent effort disabled,
	// Codex's persistent mode (see variant).
	Ultra      bool
	Persistent bool
	Getenv     func(string) string
	// transports are the engine's; nil gives the client its own.
	transports *transports
	inputs     *responsesapi.InputCache
	// side selects the bounded, stateless HTTP path for a side question.
	side bool
	// turnState is the run's, which its clients share (turnstate.go); nil
	// gives the client its own.
	turnState *atomic.Pointer[string]
	// socket, when set, is the session's WebSocket for its turn requests
	// (socket.go).
	socket *responsesapi.WebSocketTransport
}

// Provider combines core defaults with the engine's client and advisor policy.
type Provider struct {
	Name         string
	BaseURL      string
	DefaultModel string
	// APIKeyEnv is empty when the client finds its own credentials.
	APIKeyEnv string
	// Priority says whether the provider accepts service_tier "priority".
	Priority bool
	// WebSearch says whether the provider runs the hosted web_search tool.
	WebSearch bool
	// RemoteCompaction says whether the provider compacts a history into an
	// encrypted item (remotecompact.go), as Codex's OpenAI providers do.
	RemoteCompaction bool
	// Advisor says whether the advisor's model backend runs on the
	// provider (advisor.go): the subscription's models on openai-codex.
	Advisor   bool
	NewClient func(ClientConfig) (Client, error)
}

var errNoPriority = errors.New("this provider has no priority processing")

// Priority reports whether the named provider of DefaultProviders accepts
// priority processing, for checks made before an engine exists.
func Priority(name string) bool {
	for _, p := range DefaultProviders() {
		if p.Name == name {
			return p.Priority
		}
	}

	return false
}

// AdvisorProvider reports whether the named provider of DefaultProviders
// runs the advisor's model backend, for checks made before an engine
// exists.
func AdvisorProvider(name string) bool {
	for _, p := range DefaultProviders() {
		if p.Name == name {
			return p.Advisor
		}
	}

	return false
}

// DefaultProviders are the runner's providers, with clients whose retries
// the engine can watch (clients.go).
func DefaultProviders() []Provider {
	catalog := clients.DefaultProviders()
	providers := make([]Provider, 0, len(catalog))
	for _, p := range catalog {
		var build func(ClientConfig) (Client, error)
		switch p.Name {
		case "ollama":
			build = ollamaClient
		case "openai":
			build = openaiClient
		case codexauth.Provider:
			build = codexClient
		case "openrouter":
			build = openrouterClient
		case "fireworks":
			build = fireworksClient
		default:
			continue // a core provider also needs a host client
		}
		if !p.Priority {
			build = noPriority(build)
		}
		providers = append(providers, Provider{
			Name: p.Name, BaseURL: p.BaseURL, DefaultModel: p.DefaultModel, APIKeyEnv: p.APIKeyEnvironment,
			Priority: p.Priority, WebSearch: p.WebSearch, RemoteCompaction: p.RemoteCompaction,
			Advisor: p.Name == codexauth.Provider, NewClient: build,
		})
	}

	return providers
}

// noPriority refuses priority processing, for a provider without it.
func noPriority(build func(ClientConfig) (Client, error)) func(ClientConfig) (Client, error) {
	return func(c ClientConfig) (Client, error) {
		if c.ServiceTier != "" {
			return nil, errNoPriority
		}

		return build(c)
	}
}

// remoteAdapter is a Responses adapter and the remote client it closes.
type remoteAdapter struct {
	llm.Adapter

	remote *primitives.RemoteClient
}

func (a remoteAdapter) Close() error { return a.remote.Close() }
