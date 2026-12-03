package evalrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/viktordanov/uah-core/harness/llm"

	"github.com/viktordanov/uah/internal/compaction"
	"github.com/viktordanov/uah/internal/engine/embedded"
)

// StubSummary stands in for a summary no source has, so the tables still
// compare what the rest of a strategy keeps. Its facts count for nothing.
const StubSummary = "(no summary offline)"

// Where a summary came from.
const (
	SourceRecorded = "recorded"
	SourceCache    = "cache"
	SourceModel    = "model"
	SourceStub     = "stub"
)

// Summaries finds a summary for a covered history: the session's own
// compaction log (for the default prompt), the cache, a model when Live is
// set (the result is cached), else the stub.
type Summaries struct {
	// Dir caches summaries by the covered items' hash and the prompt ("":
	// no cache).
	Dir string
	// Prompt is the summary prompt ("": Codex's).
	Prompt string
	// Live writes a summary that no other source has; nil never calls a
	// model.
	Live compaction.Summarizer

	mu       sync.Mutex
	recorded map[string]string // covered hash -> summary
	// Sources counts the summaries by source.
	Sources map[string]int
}

// Record adds the summaries of a session's compaction log.
func (s *Summaries) Record(sessionsDir, id string) error {
	records, _, err := compaction.OpenLog(sessionsDir, id).Records()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recorded == nil {
		s.recorded = map[string]string{}
	}
	for _, r := range records {
		if r.Summary != "" && r.Hash != "" {
			s.recorded[r.Hash] = r.Summary
		}
	}

	return nil
}

// Get is the summary of view, the system message and the covered items
// whose hash is hash.
func (s *Summaries) Get(ctx context.Context, view []llm.Item, hash string) (string, error) {
	s.mu.Lock()
	text, ok := s.recorded[hash]
	s.mu.Unlock()
	if ok && s.Prompt == "" {
		s.count(SourceRecorded)

		return text, nil
	}
	file := s.file(hash)
	if file != "" {
		if data, err := os.ReadFile(file); err == nil {
			s.count(SourceCache)

			return string(data), nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("failed to read the summary cache: %w", err)
		}
	}
	if s.Live == nil {
		s.count(SourceStub)

		return StubSummary, nil
	}
	sum, err := s.Live(ctx, view)
	if err != nil {
		return "", err
	}
	if file != "" {
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			return "", fmt.Errorf("failed to make the summary cache: %w", err)
		}
		if err := os.WriteFile(file, []byte(sum.Text), 0o600); err != nil {
			return "", fmt.Errorf("failed to write the summary cache: %w", err)
		}
	}
	s.count(SourceModel)

	return sum.Text, nil
}

func (s *Summaries) file(hash string) string {
	if s.Dir == "" {
		return ""
	}
	prompt := s.Prompt
	if prompt == "" {
		prompt = compaction.Prompt
	}
	key := sha256.Sum256([]byte(hash + "\x00" + prompt))

	return filepath.Join(s.Dir, hex.EncodeToString(key[:])+".txt")
}

func (s *Summaries) count(source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Sources == nil {
		s.Sources = map[string]int{}
	}
	s.Sources[source]++
}

// Live is a Summarizer that asks model on the named provider with the
// prompt ("": Codex's), with the provider's own credentials, as a session's
// compaction does. The returned close releases the client.
func Live(provider, model string, effort llm.ReasoningEffort, prompt string, getenv func(string) string) (compaction.Summarizer, func() error, error) {
	return liveCharged(provider, model, effort, prompt, getenv, nil)
}

// liveCharged is Live with charge called before every request it sends (nil:
// none): Summarize's retries on an overflowing context are requests too.
// With charge the client does not retry by itself, so each request the
// provider sees is one charge.
func liveCharged(provider, model string, effort llm.ReasoningEffort, prompt string, getenv func(string) string, charge func() error) (compaction.Summarizer, func() error, error) {
	attempts := 3
	if charge != nil {
		attempts = 1
	}
	for _, p := range embedded.DefaultProviders() {
		if p.Name != provider {
			continue
		}
		key := ""
		if p.APIKeyEnv != "" {
			key = getenv(p.APIKeyEnv)
		}
		client, err := p.NewClient(embedded.ClientConfig{APIKey: key, BaseURL: p.BaseURL, MaxAttempts: attempts, Getenv: getenv})
		if err != nil {
			return nil, nil, fmt.Errorf("failed to make the %s client: %w", provider, err)
		}
		call := compaction.SummaryCall{Adapter: charged(client, charge), Model: model, Effort: effort, Window: compaction.DefaultContextWindow, Prompt: prompt, CacheKey: "uah-compaction-eval"}

		return func(ctx context.Context, view []llm.Item) (compaction.Summary, error) {
			return compaction.Summarize(ctx, call, view) // Summarize wraps its errors
		}, client.Close, nil
	}

	return nil, nil, fmt.Errorf("unknown provider %q", provider)
}

// chargedAdapter calls charge before each request, and sends none when
// charge fails (the run's calls are spent).
type chargedAdapter struct {
	llm.Adapter

	charge func() error
}

func (a chargedAdapter) Respond(ctx context.Context, req llm.Request, opts llm.RequestOptions) (llm.Response, error) {
	if err := a.charge(); err != nil {
		return llm.Response{}, err
	}

	return a.Adapter.Respond(ctx, req, opts) //nolint:wrapcheck // the adapter's own error, which llmcall wraps
}

// charged is adapter with charge before each request (nil: adapter as is).
func charged(adapter llm.Adapter, charge func() error) llm.Adapter {
	if charge == nil {
		return adapter
	}

	return chargedAdapter{Adapter: adapter, charge: charge}
}
