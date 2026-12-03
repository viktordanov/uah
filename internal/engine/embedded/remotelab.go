package embedded

import (
	"errors"
	"fmt"
	"strings"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
)

// LabRemote is a provider's remote compaction outside a session, for the
// compaction lab (internal/compaction/evalrun): the client, the switcher,
// and the transport a session's compactor uses (compactremote.go), so the
// call and the item are what a session would send and get, with no tools.
type LabRemote struct {
	sw       *switcher
	model    string
	effort   llm.ReasoningEffort
	cacheKey string
}

// NewLabRemote builds the remote compaction of provider for model at
// effort, with the provider's own credentials (getenv) at baseURL ("": the
// provider's).
func NewLabRemote(provider, baseURL, model string, effort llm.ReasoningEffort, cacheKey string, getenv func(string) string) (*LabRemote, error) {
	for _, p := range DefaultProviders() {
		if p.Name != provider {
			continue
		}
		if !p.RemoteCompaction {
			return nil, fmt.Errorf("provider %s has no remote compaction", provider)
		}
		key, err := providerKey(p, getenv)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(baseURL) == "" {
			baseURL = p.BaseURL
		}
		const attempts = 3
		sw, err := newSwitcher(model, variant{}, attempts, func(variant) (Client, error) {
			c, err := p.NewClient(ClientConfig{APIKey: key, BaseURL: baseURL, MaxAttempts: attempts, Getenv: getenv})
			if err != nil {
				return nil, fmt.Errorf("failed to create the %s client: %w", p.Name, err)
			}

			return c, nil
		})
		if err != nil {
			return nil, err
		}

		return &LabRemote{sw: sw, model: model, effort: effort, cacheKey: cacheKey}, nil
	}

	return nil, errors.New("unknown provider " + provider)
}

// For is the remote compaction of one compaction of history (the system
// message first), whose latest record is latest (nil: none): a later
// round sends that record's item in place of its placeholder, and pins
// the effort its covered history last set, as a session does.
func (r *LabRemote) For(history []llm.Item, latest *compaction.Record) compaction.RemoteCompactor {
	c := &compactor{next: r.sw}
	if latest != nil {
		rec := *latest
		c.record = &rec
	}

	return remoteCompactor{
		c: c, latest: latest,
		req:  llm.Request{Model: llm.Model{ID: r.model, ReasoningEffort: r.effort}, Input: history},
		opts: llm.RequestOptions{CacheKey: r.cacheKey},
	}
}

// Close releases the clients.
func (r *LabRemote) Close() error { return r.sw.Close() }
