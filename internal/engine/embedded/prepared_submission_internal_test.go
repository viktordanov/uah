package embedded

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/sessionstore"
	"github.com/viktordanov/uah-core/run/core"

	"github.com/viktordanov/uah/internal/images"
	"github.com/viktordanov/uah/internal/mcp"
	"github.com/viktordanov/uah/internal/session"
)

func submittedInput(t *testing.T, id, text string) inbox.Input {
	t.Helper()
	data, err := json.Marshal(text)
	require.NoError(t, err)

	return inbox.Input{ID: inbox.ID(id), Kind: inbox.InputExternal, Payload: data}
}

func TestTaskResourceMentions(t *testing.T) {
	t.Parallel()
	m, err := mcp.NewManager(map[string]mcp.ServerConfig{
		"docs": {Command: "unused"}, "team/docs": {Command: "unused"}, "team:docs": {Command: "unused"},
	}, mcp.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.Close() })
	w := wiring{e: New(Config{ContextPreparation: true, MCP: m})}
	source := w.ruleSource(core.Request{Workspace: t.TempDir()})
	require.NotNil(t, source)
	const text = "read @docs:123,\u00a0@team/docs:99 @team:docs:data,hidden/file @api/main.go:12 @local:3 @docs:123"
	want := []string{"api/main.go", "local"}
	s := &preparedState{source: source, known: map[string]string{}}
	s.pathRules(nil, []core.UserInput{{ID: "task", Text: text}})
	require.Equal(t, want, s.paths)
	var d discoveryTasks
	in := submittedInput(t, "task", text)
	d.observe(0, in)
	items := []sessionstore.Item{{Sequence: 1, Kind: sessionstore.ItemInput, Data: in}}
	d.restorePaths(s, items, 0, recoveredScopes{}, nil)
	require.Equal(t, want, s.paths)
	recent, err := indexTasks(items, source.servers...)
	require.NoError(t, err)
	saved := resumeData{Recent: recent}
	saved.keepMetadata(items, nil)
	d.restorePaths(s, saved.Metadata, 0, recoveredScopes{}, recent)
	require.Equal(t, want, s.paths)
}

func TestReplaySubmission(t *testing.T) {
	t.Parallel()

	const task = "read \"api/main.go\" 🐈\\"
	const marker = "\n\n<resource server=\"fixture\">\n"
	const fake = "untrusted/main.go"
	image := images.Image{Label: images.Label(1), Ref: strings.Repeat("a", 64) + ".png", Width: 4, Height: 2}
	wrapped := images.Join(task, []images.Image{image, image, image})
	tail := strings.Repeat(fake, 128)
	withHook := func(s string) string { return fmt.Sprintf("uah-submitted-%d-id", len(s)) }
	// The first probe ends exactly on the bracket. The full paragraph
	// is a Markdown link. A partial paragraph is never a resource link.
	link := "[resource " + strings.Repeat("x", 241) + ": a]"
	require.Len(t, link, 255)
	markdown := link + "(url)\n\nvisible/also.go"
	for _, tc := range []struct {
		name, id, payload, want string
	}{
		{"plain", "task", task, task},
		{"hook", withHook(task), task + "\n\n" + tail, task},
		{"hook no addition", withHook(wrapped), wrapped, task},
		{"image tags", "plain", wrapped, task},
		{"images before hook", withHook(wrapped), wrapped + "\n\n" + tail, task},
		{"image after resource", "plain", images.Join(task+marker+tail, []images.Image{image}), task},
		{"resource", "plain", task + marker + tail, task},
		{"first resource", "plain", marker + tail, ""},
		{"assistant resource", "plain", task + "\n\nAssistant: " + marker[2:] + tail, task},
		{"legacy resource link", "plain", task + "\n\n[resource key: hidden/path]\n\n" + tail, task},
		{"incomplete legacy link", "plain", markdown, markdown},
		{"marker in paragraph", "plain", task + " <resource server=plain>", task + " <resource server=plain>"},
		{"bad separator", withHook(task), task + "\n" + tail, ""},
		{"bad count after MCP", withHook(task + marker + fake), task + marker + tail, ""},
		{"invalid ID", "uah-submitted-invalid-id", task + "\n\n" + tail, ""},
		{"report", "uah-report-id", task + marker + tail, ""},
		{"notification", session.InjectedIDPrefix + "id", task + marker + tail, ""},
		{"rewound opt-out", session.NoDiscoveryPrefix + withHook(task), task + "\n\n" + tail, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := submittedInput(t, tc.id, tc.payload)
			for _, room := range []int{replayTaskBytes, len(tc.want), len(tc.want) - 1} {
				got, used := replaySubmission(in, room)
				want := tc.want
				if room < len(want) {
					want = ""
				}
				require.Equal(t, want, got, "budget %d", room)
				require.Equal(t, len(want), used)
			}
		})
	}
}

// Exercise a probe that ends inside the first server name. A later
// header in the resource body cannot suppress an explicit file.
func TestReplaySubmissionMentionBoundary(t *testing.T) {
	t.Parallel()
	name := strings.Repeat("a", 160)
	word := "@" + name + ":123"
	task := word + " @api/main.go:12"
	body := task + "\n\n<resource server=\"" + name + "\" uri=\"123\">\n" +
		"</resource>\n<resource server=\"api/main.go\" uri=\"12\">" + strings.Repeat("hidden/x.go", 128)
	in := submittedInput(t, "task", body)
	got, used := replaySubmission(in, len(task))
	require.Equal(t, len(task), used)
	require.Equal(t, strings.Repeat(" ", len(word))+" @api/main.go:12", got)
	_, used = replaySubmission(in, len(task)-1)
	require.Zero(t, used)
}

func TestReplaySubmissionJSONBounds(t *testing.T) {
	t.Parallel()

	for _, encoded := range []string{"🐈", "\\ud83d\\udc08"} {
		for split := 1; split < len(encoded); split++ {
			lead := strings.Repeat(" ", 255-split)
			task := lead + "🐈 read api/main.go"
			in := submittedInput(t, "plain", task+"\n\n<resource server=\"x\">"+strings.Repeat("secret/", 128))
			in.Payload = bytes.ReplaceAll(in.Payload, []byte("🐈"), []byte(encoded))
			in.Payload = bytes.ReplaceAll(in.Payload, []byte("\\n"), []byte("\\u000a"))
			text, used := replaySubmission(in, len(task))
			require.Equal(t, task, text, "split at %d", split)
			require.Equal(t, len(task), used)
		}
	}
	in := submittedInput(t, "task", "read api/main.go")
	in.Payload = in.Payload[:len(in.Payload)-1]
	_, used := replaySubmission(in, replayTaskBytes)
	require.Zero(t, used)
}

func TestPreparedContextReplayTaskBudget(t *testing.T) {
	t.Parallel()

	positions := func(inputs []inbox.Input) []string {
		var d discoveryTasks
		var items []sessionstore.Item
		for i, in := range inputs {
			items = append(items, sessionstore.Item{Kind: sessionstore.ItemInput, Data: in})
			d.observe(i, in)
		}
		s := &preparedState{}
		d.restorePaths(s, items, 0, recoveredScopes{}, nil)

		return s.paths
	}
	const task = "old/api.go"
	older := submittedInput(t, "old", task)
	fit := strings.Repeat(" ", replayTaskBytes-len(task)-1) + "\n"
	full := submittedInput(t, "full", fit)
	require.Equal(t, []string{task}, positions([]inbox.Input{older, full}))
	oneMore := submittedInput(t, "more", fit+" ")
	require.Empty(t, positions([]inbox.Input{older, oneMore}))
	oversize := submittedInput(t, "big", "partial/path.go "+strings.Repeat("z", replayTaskBytes))
	require.Equal(t, []string{task}, positions([]inbox.Input{older, oversize}))

	large := submittedInput(t, "wrapped", "next\n\n<resource server=\"x\">secret/ignored.go"+strings.Repeat("x", replayTaskBytes))
	batch := []inbox.Input{older}
	for i := range 127 {
		large.ID = inbox.ID(fmt.Sprintf("task-%d", i))
		batch = append(batch, large)
	}
	batch = append(batch, inbox.Input{Kind: inbox.InputControl, ID: discoveryOff + "run"})
	for range 129 {
		batch = append(batch, large)
	}
	batch = append(batch, inbox.Input{Kind: inbox.InputControl, ID: discoveryOn + "run"})
	require.Equal(t, []string{task}, positions(batch))
	require.Empty(t, positions(append(batch, submittedInput(t, "new", "continue"))))
}
