package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// State is where a server is in its lifecycle.
type State string

const (
	StateStarting State = "starting"
	StateReady    State = "ready"
	StateFailed   State = "failed"
	StateDisabled State = "disabled"
	// StateNeedsLogin is an HTTP server that asked for OAuth without a
	// usable login; `uah mcp login <name>` fixes it, and the next run or
	// /mcp reconnects it.
	StateNeedsLogin State = "needs_login"
	// StateRestarting is a server that stopped on its own and is being
	// started again; calls wait for it.
	StateRestarting State = "restarting"
)

var discard = slog.New(slog.DiscardHandler)

// ErrClosed is a manager used after Close.
var ErrClosed = errors.New("the MCP servers were closed")

// Options configure a Manager.
type Options struct {
	// Workspace is a stdio server's directory unless it sets cwd.
	Workspace string
	// Getenv reads the variables servers get (default os.Getenv).
	Getenv func(string) string
	// Logger receives stdio servers' standard error, one record per line,
	// and problems that do not fail a call (default: discarded).
	Logger *slog.Logger
	// Credentials holds OAuth logins; nil turns OAuth off, so a server
	// that asks for it fails.
	Credentials CredentialStore
	// HTTPClient makes OAuth discovery and token requests (default
	// http.DefaultClient).
	HTTPClient *http.Client
	// ServerFile names the configuration file AlwaysAllow saves a server's
	// tool approval to; nil or "" saves nothing.
	ServerFile func(server string) string
	// SearchServers names servers eligible for discovery on supported models.
	SearchServers []string
	// RestartDelay is the wait before the first restart of a server that
	// stopped (default DefaultRestartDelay); each later one doubles it.
	RestartDelay time.Duration
}

// Tool is an MCP tool as the model sees it.
type Tool struct {
	// Name is the qualified name, mcp__<server>__<tool>.
	Name        string
	Server      string
	Tool        string // the server's own name for it
	Description string
	InputSchema map[string]any
	ReadOnly    bool
	// Deferred is a hint for this run only. It never grants or removes access.
	Deferred bool
	// AutoAsks is Codex's annotation rule for approval_mode auto: a
	// destructive tool asks, a read-only one does not, and otherwise it asks
	// unless marked both non-destructive and closed-world.
	AutoAsks bool
	Approval ApprovalMode
}

// NeedsApproval applies approval_mode as Codex does: prompt always asks,
// writes asks unless the tool is read-only, auto follows the tool's
// annotations, and approve never asks.
func (t Tool) NeedsApproval() bool {
	switch t.Approval {
	case ApprovalApprove:
		return false
	case ApprovalAuto:
		return t.AutoAsks
	case ApprovalWrites:
		return !t.ReadOnly
	case ApprovalPrompt:
	}

	return true
}

// Manager starts the configured servers on first use and keeps them until
// Close. It is safe for concurrent use.
type Manager struct {
	configs map[string]ServerConfig
	// unsupported holds the servers whose auth uah does not support: they
	// fail with the reason instead of starting.
	unsupported map[string]error
	opts        Options

	mu      sync.Mutex
	closed  bool            // Close was called: nothing starts again
	ctx     context.Context // the servers' lifetime, until Close
	cancel  context.CancelFunc
	servers map[string]*server // nil until started
	// progress wakes waiting catalogs when any connection settles.
	progress chan struct{}
	// tools caches qualified definitions until a server lists different tools.
	tools []Tool
}

// NewManager returns a manager for the servers, keyed by name. It starts
// nothing until a run, Start, Tools, or Status. An invalid server fails it, except
// that a server with an auth uah does not support only fails to start.
func NewManager(servers map[string]ServerConfig, opts Options) (*Manager, error) {
	opts.SearchServers = slices.Clone(opts.SearchServers)
	unsupported := map[string]error{}
	for _, name := range slices.Sorted(maps.Keys(servers)) {
		err := servers[name].Validate()
		switch {
		case errors.Is(err, ErrUnsupportedAuth):
			unsupported[name] = err
		case err != nil:
			return nil, fmt.Errorf("mcp_servers.%s: %w", name, err)
		}
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Logger == nil {
		opts.Logger = discard
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = http.DefaultClient
	}
	if opts.RestartDelay <= 0 {
		opts.RestartDelay = DefaultRestartDelay
	}

	return &Manager{configs: maps.Clone(servers), unsupported: unsupported, opts: opts}, nil
}

// Start connects all enabled servers in the background, once each.
func (m *Manager) Start() { m.start(nil) }

// start connects just the servers the caller can use (nil means all).
// Runs with different scopes share the connections. The channels signal
// completion of the initial dials, for callers that need a full report.
func (m *Manager) start(want map[string]bool) []<-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	if m.servers == nil {
		m.ctx, m.cancel = context.WithCancel(context.Background())
		m.servers = map[string]*server{}
	}
	var starting []<-chan struct{}
	for name, cfg := range m.configs {
		if _, ok := want[name]; want != nil && !ok {
			continue
		}
		s := m.servers[name]
		if s == nil {
			s = newServer(name, cfg, m.opts)
			m.servers[name] = s
			switch {
			case s.state == StateDisabled:
			case m.unsupported[name] != nil:
				s.state, s.err = StateFailed, m.unsupported[name]
			default:
				s.settled = make(chan struct{})
				go m.connect(m.ctx, s)
			}
		}
		if s.state == StateStarting {
			starting = append(starting, s.settled)
		}
	}

	return starting
}

func waitFor(ctx context.Context, pending []<-chan struct{}) error {
	for _, settled := range pending {
		select {
		case <-settled:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}

// Tools waits for the full catalog, including login changes, for callers
// such as doctor. Model runs use RunCatalog with their own scope instead.
func (m *Manager) Tools(ctx context.Context) ([]Tool, error) {
	if err := waitFor(ctx, m.start(nil)); err != nil {
		return nil, fmt.Errorf("failed to start MCP servers: %w", err)
	}
	if err := waitFor(ctx, m.relogin(true)); err != nil {
		return nil, fmt.Errorf("failed to reconnect MCP servers: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrClosed
	}
	for _, name := range slices.Sorted(maps.Keys(m.servers)) {
		s := m.servers[name]
		if s.cfg.Required && (s.state == StateFailed || s.state == StateNeedsLogin) {
			return nil, fmt.Errorf("the required MCP server %s failed to start: %w", name, s.err)
		}
	}

	return slices.Clone(m.definitions()), nil
}

// Close stops the servers for good: the closed state is set under the
// same lock Start checks, so nothing starts a server afterwards. Closing
// again does nothing.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()

		return nil
	}
	servers, cancel := m.servers, m.cancel
	m.closed = true
	m.servers, m.tools, m.cancel = nil, nil, nil
	if cancel != nil {
		cancel()
	}
	for _, s := range servers {
		m.settleLocked(s) // calls waiting for a restart stop waiting
	}
	m.mu.Unlock()
	var errs []error
	for _, s := range servers {
		m.mu.Lock()
		session, state := s.session, s.state
		m.mu.Unlock()
		if session == nil {
			continue
		}
		// A server that stopped on its own was reported then; its exit
		// status is no news.
		if err := session.Close(); err != nil && state == StateReady && !errors.Is(err, sdk.ErrConnectionClosed) {
			errs = append(errs, fmt.Errorf("failed to close the MCP server %s: %w", s.name, err))
		}
	}

	return errors.Join(errs...)
}
