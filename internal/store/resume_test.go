package store_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/run/harness"
	"github.com/viktordanov/uah-core/run/stream"

	"github.com/viktordanov/uah/internal/app"
	"github.com/viktordanov/uah/internal/session"
	"github.com/viktordanov/uah/internal/store"
)

func TestResumeLiteralPrefix(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback=%t", fallback), func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			if fallback {
				require.NoError(t, os.Mkdir(filepath.Join(dir, "uah.db"), 0o700))
			}
			for i, id := range []string{"abc", "abc-other", "AbC", "import[*?]", "import-1"} {
				path := filepath.Join(dir, "runs", fmt.Sprint(i))
				require.NoError(t, os.MkdirAll(path, 0o700))
				data, err := json.Marshal(stream.SummaryDTO{RunID: fmt.Sprint(i), SessionID: id, StartedAt: time.Unix(int64(i), 0), Status: "ok"})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(path, harness.SummaryFile), data, 0o600))
			}
			sessions := filepath.Join(dir, "sessions")
			require.NoError(t, os.Mkdir(sessions, 0o700))
			for _, id := range []string{"abc-unused", "import"} {
				require.NoError(t, os.WriteFile(filepath.Join(sessions, id+".uah.json"), []byte(`{"source":"tui"}`), 0o600))
			}
			for ref, want := range map[string]string{"abc": "abc", "Ab": "AbC", "abc-u": "abc-unused", "import": "import", "import[*?": "import[*?]", "abc-o": "abc-other"} {
				info, err := app.FindSession(ctx, dir, ref)
				require.NoError(t, err, ref)
				require.Equal(t, want, info.ID)
			}
			_, err := app.FindSession(ctx, dir, "ab")
			require.ErrorContains(t, err, "matches 3 sessions")
			for _, ref := range []string{"ab*", "abc?", "[ab]", "abc\x00bogus", "../abc"} {
				_, err = app.FindSession(ctx, dir, ref)
				require.ErrorContains(t, err, "no session matches", ref)
			}
		})
	}
}

func TestPickerMatchesFullListing(t *testing.T) {
	dir := t.TempDir()
	sessions := filepath.Join(dir, "sessions")
	require.NoError(t, os.Mkdir(sessions, 0o700))
	created := time.Unix(1, 0).UTC()
	for i := range 320 {
		id := sessionID(i)
		sc := session.Sidecar{Created: created, Source: session.SourceTUI}
		switch i % 5 {
		case 0:
			sc.Source = session.SourceReview
			sc.Held = []string{"review findings"}
			sc.FirstPrompt = "review target"
		case 1:
			sc.Source = session.SourceSubagent
			sc.Held = []string{"child message"}
		case 2:
			sc.Source = session.SourceRun
			sc.Held = []string{"script"}
		case 3:
			sc.Held = []string{"user message"}
		}
		data, err := json.Marshal(sc)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(sessions, id+".uah.json"), data, 0o600))
	}
	// A legacy or converted session may have a transcript and no sidecar.
	data, err := os.ReadFile("../sessionfile/testdata/recorded.session.jsonl")
	require.NoError(t, err)
	for _, id := range []string{"import", "subagent-import"} {
		require.NoError(t, os.WriteFile(filepath.Join(sessions, id+".session.jsonl"), data, 0o600))
	}
	indexed := []session.Info{{ID: "chat", Runs: 1}, {ID: "script", Source: session.SourceRun, Runs: 2}}
	all, err := session.WithHistory(dir, indexed)
	require.NoError(t, err)
	want := session.Interactive(all)
	require.Len(t, want, 130)
	got, err := session.PickerSessions(dir, indexed)
	require.NoError(t, err)
	require.Equal(t, want, got)
}

// BenchmarkResumeLibrary separates picker work from a targeted ID lookup.
// A warm SQLite index coexists with empty launches, children and reviews.
func BenchmarkResumeLibrary(b *testing.B) {
	dir := manyRuns(b, 200, 10)
	sessions := filepath.Join(dir, "sessions")
	require.NoError(b, os.MkdirAll(sessions, 0o700))
	for i := range 700 {
		sc := session.Sidecar{Source: session.SourceTUI, Workspace: dir}
		if i%4 == 0 {
			sc.Source = session.SourceSubagent
		}
		if i%13 == 0 {
			sc.Source = session.SourceReview
			sc.Held = []string{"review findings"}
		}
		data, err := json.Marshal(sc)
		require.NoError(b, err)
		require.NoError(b, os.WriteFile(filepath.Join(sessions, sessionID(i)+".uah.json"), data, 0o600))
	}
	_, err := store.List(b.Context(), dir)
	require.NoError(b, err)
	b.Run("picker", func(b *testing.B) {
		for b.Loop() {
			infos, err := store.List(b.Context(), dir)
			require.NoError(b, err)
			got, err := session.PickerSessions(dir, infos)
			require.NoError(b, err)
			require.NotEmpty(b, session.InDir(got, dir))
		}
	})
	b.Run("id", func(b *testing.B) {
		id := sessionID(100)
		for b.Loop() {
			got, err := app.FindSession(b.Context(), dir, id)
			require.NoError(b, err)
			require.Equal(b, 10, got.Runs)
		}
	})
}
