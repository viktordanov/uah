package app_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/config"
	"github.com/viktordanov/uah/internal/models"
	"github.com/viktordanov/uah/internal/session"
)

// modelsServer is the ChatGPT backend's models endpoint listing slugs.
func modelsServer(t *testing.T, slugs ...string) string {
	t.Helper()
	body := `{"models":[`
	for i, s := range slugs {
		if i > 0 {
			body += ","
		}
		body += `{"slug":"` + s + `","visibility":"list","priority":` + string(rune('1'+i)) + `}`
	}
	body += `]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.URL.Query().Get("client_version") != models.CodexClientVersion {
			http.NotFound(w, r)

			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

func TestPickerWaitsForSelectionBeforeRefreshingModels(t *testing.T) {
	_, in := setupEnv(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, `{"models":[{"slug":"gpt-6.3-astra","visibility":"list","priority":1,"context_window":765432}]}`)
	}))
	defer server.Close()
	in.BaseURL, in.Interactive = server.URL, true
	preview, err := app.SetupPicker(t.Context(), in)
	require.NoError(t, err)
	assert.Nil(t, preview.Engine)
	assert.NotNil(t, preview.Models)
	assert.Zero(t, requests.Load())

	selected, err := app.Setup(t.Context(), in, io.Discard)
	require.NoError(t, err)
	assert.Equal(t, int32(1), requests.Load())
	assert.Equal(t, "gpt-6.3-astra", selected.Options.Settings.Model)
	window, known := selected.Models.Window(selected.Options.Settings.Model)
	require.True(t, known)
	assert.Equal(t, int64(765432), window, "the selected catalog provides the context meter's limit")
}

// TestDefaultModel: on openai-codex without a named model, a session gets
// gpt-6.3-astra when the login's list has it, else gpt-6.1-sol when it has
// that, else gpt-6-sol; a named model stays whatever the list says. On
// openai the fallback is gpt-6-astra.
func TestDefaultModel(t *testing.T) {
	for name, c := range map[string]struct {
		slugs []string
		model string
		want  string
	}{
		"listed":             {slugs: []string{"gpt-6.3-astra", "gpt-6.1-sol", "gpt-6-sol"}, want: "gpt-6.3-astra"},
		"previous default":   {slugs: []string{"gpt-6.2-sol", "gpt-6.1-sol", "gpt-6-sol"}, want: "gpt-6.1-sol"},
		"not yet rolled out": {slugs: []string{"gpt-6-astra", "gpt-6-sol", "gpt-6-luna"}, want: "gpt-6-sol"},
		"no list":            {want: "gpt-6-sol"},
		"named":              {slugs: []string{"gpt-6.3-astra"}, model: "gpt-6-luna", want: "gpt-6-luna"},
	} {
		t.Run(name, func(t *testing.T) {
			_, in := setupEnv(t)
			if c.slugs != nil {
				in.BaseURL = modelsServer(t, c.slugs...)
			}
			in.Model = c.model

			res, err := app.Setup(context.Background(), in, io.Discard)

			require.NoError(t, err)
			assert.Equal(t, c.want, res.Options.Settings.Model)
		})
	}
}

// TestEffortNotice: effort ultra on a model whose entry does not list it
// opens the session with a warning; the provider decides.
func TestEffortNotice(t *testing.T) {
	_, in := setupEnv(t)
	in.Model, in.Effort = "gpt-6-luna", "ultra"

	res, err := app.Setup(context.Background(), in, io.Discard)

	require.NoError(t, err)
	assert.Equal(t, "ultra", res.Options.Settings.Effort)
	assert.Contains(t, res.Options.Notices, "gpt-6-luna does not list effort ultra (it lists low, medium, high, xhigh, max); the provider may refuse it")

	in.Model = "gpt-6-sol"
	res, err = app.Setup(context.Background(), in, io.Discard)
	require.NoError(t, err)
	assert.Empty(t, res.Options.Notices)
}

// TestVerbosity: --model-verbosity wins over model_verbosity, and a model
// whose entry does not support verbosity opens with Codex's warning.
func TestVerbosity(t *testing.T) {
	_, in := setupEnv(t)
	in.Model = "gpt-6.1-sol"
	r, err := app.Resolve(in, session.Info{}, config.Config{ModelVerbosity: "high"})
	require.NoError(t, err)
	assert.Equal(t, "high", r.Verbosity)
	in.ModelVerbosity = "medium"
	r, err = app.Resolve(in, session.Info{}, config.Config{ModelVerbosity: "high"})
	require.NoError(t, err)
	assert.Equal(t, "medium", r.Verbosity)

	res, err := app.Setup(context.Background(), in, io.Discard)
	require.NoError(t, err)
	assert.Empty(t, res.Options.Notices)

	in.Model = "gpt-unlisted"
	res, err = app.Setup(context.Background(), in, io.Discard)
	require.NoError(t, err)
	assert.Contains(t, res.Options.Notices, "model_verbosity is set but ignored as the model does not support verbosity: gpt-unlisted")
}

func TestDefaultModelFromCatalog(t *testing.T) {
	t.Parallel()
	live := models.Catalog{Origin: models.OriginLive, Models: []models.Model{{ID: "gpt-6.3-astra"}, {ID: "gpt-6.1-sol"}}}
	assert.Equal(t, app.DefaultCodexModel, app.DefaultModel(app.CodexProvider, live))
	assert.Equal(t, app.DefaultCodexModel, app.DefaultModel(models.ProviderOpenAI, live))
	previous := models.Catalog{Origin: models.OriginLive, Models: []models.Model{{ID: "gpt-6.1-sol"}}}
	assert.Equal(t, app.PreviousCodexModel, app.DefaultModel(app.CodexProvider, previous), "a login without gpt-6.3-astra")
	assert.Equal(t, app.PreviousCodexModel, app.DefaultModel(models.ProviderOpenAI, previous))
	assert.Equal(t, app.FallbackCodexModel, app.DefaultModel(app.CodexProvider, models.Bundled(models.ProviderCodex)), "the bundled list lists it for every login")
	assert.Equal(t, "gpt-6-astra", app.DefaultModel(models.ProviderOpenAI, models.Bundled(models.ProviderOpenAI)), "the runner's default")

	r := app.Resolved{Settings: session.Settings{Model: "gpt-6-luna"}}
	r.SettleModel(live)
	assert.Equal(t, "gpt-6-luna", r.Settings.Model, "a named model stays")
}

// TestVerbosity_ACachedListWithoutTheModel: a list cached before the model
// came (here one with gpt-6.2-astra alone) does not make the bundled
// gpt-6.3-astra look unable to take model_verbosity. The session opens
// without the warning, as its requests send the setting.
func TestVerbosity_ACachedListWithoutTheModel(t *testing.T) {
	_, in := setupEnv(t)
	in.BaseURL = modelsServer(t, "gpt-6.2-astra")
	_, err := app.Setup(context.Background(), in, io.Discard) // caches the list
	require.NoError(t, err)
	cached := models.New(models.Options{Dir: models.CacheDir(in.StateDir)}).Cached(models.ProviderCodex)
	require.Equal(t, models.OriginCached, cached.Origin)
	_, has := cached.Metadata("gpt-6.3-astra")
	require.False(t, has)

	in.Model, in.ModelVerbosity = "gpt-6.3-astra", "high"
	res, err := app.Setup(context.Background(), in, io.Discard)
	require.NoError(t, err)
	assert.Empty(t, res.Options.Notices)
}
