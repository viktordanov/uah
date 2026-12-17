package mcp

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"
)

// optionalGrace is shared across servers. Their own startup timeouts still
// bound each dial, which continues after this run takes its snapshot.
const optionalGrace = 250 * time.Millisecond

// Catalog is one run's view of MCP. A server that becomes ready later
// contributes its tools and resources from the next run.
type Catalog struct {
	Tools    []Tool
	Ready    []string
	Pending  []string
	Failures []error
}

// ToolFilters returns just the configured tool names for preselection.
// A nil enabled list leaves the server's tools open until discovery.
func (m *Manager) ToolFilters(server string) (enabled, disabled []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.configs[server]

	return slices.Clone(cfg.EnabledTools), slices.Clone(cfg.DisabledTools)
}

// RunCatalog connects only the servers in want. A true value means the
// request named that server or one of its tools. Wait for those and the
// required servers, giving all others a single grace period in parallel.
func (m *Manager) RunCatalog(ctx context.Context, want map[string]bool) (Catalog, error) {
	if len(want) == 0 {
		return Catalog{}, nil
	}
	timer := time.NewTimer(optionalGrace)
	defer timer.Stop()
	grace := timer.C
	m.start(want)
	checked := map[*server]bool{}
	names := slices.Sorted(maps.Keys(want))
	for {
		if err := ctx.Err(); err != nil {
			return Catalog{}, err
		}
		m.mu.Lock()
		ch := m.waiting(names, want, checked, grace != nil)
		if ch == nil {
			catalog, err := m.catalog(names, want)
			m.mu.Unlock()

			return catalog, err
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return Catalog{}, ctx.Err()
		case <-grace:
			grace = nil
		case <-ch:
		}
	}
}

// Check each login once per run, including a server that first reports
// needs_login while we wait. Any completed dial wakes us so an unrelated
// slow server cannot use up the grace period before a reconnect starts.
// The caller holds mu from here through the snapshot.
func (m *Manager) waiting(names []string, want map[string]bool, checked map[*server]bool, grace bool) <-chan struct{} {
	wait := false
	for _, name := range names {
		s := m.servers[name]
		if s == nil {
			continue
		}
		if !checked[s] && m.reloginLocked(s) != nil {
			checked[s] = true
		}
		if s.settled != nil && (grace || s.cfg.Required || want[name]) {
			wait = true
		}
	}
	if !wait {
		return nil
	}
	if m.progress == nil {
		m.progress = make(chan struct{})
	}

	return m.progress
}

// catalog copies only the ready servers' definitions. The caller holds mu.
func (m *Manager) catalog(names []string, named map[string]bool) (Catalog, error) {
	if m.closed {
		return Catalog{}, ErrClosed
	}
	var out Catalog
	deferred := map[string]bool{} // entries only for ready servers
	for _, name := range names {
		s := m.servers[name]
		switch {
		case s == nil || s.state == StateDisabled:
		case s.settled != nil:
			out.Pending = append(out.Pending, name)
		case s.state == StateReady:
			out.Ready = append(out.Ready, name)
			deferred[name] = !named[name] && slices.Contains(m.opts.SearchServers, name)
		case s.cfg.Required:
			return Catalog{}, fmt.Errorf("the required MCP server %s failed to start: %w", name, s.err)
		default:
			out.Failures = append(out.Failures, fmt.Errorf("%s: %w", name, s.err))
		}
	}
	for _, t := range m.definitions() {
		if search, ready := deferred[t.Server]; ready {
			t.Deferred = search
			out.Tools = append(out.Tools, t)
		}
	}

	return out, nil
}
