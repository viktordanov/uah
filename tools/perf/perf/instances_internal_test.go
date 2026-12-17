package perf

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/viktordanov/uah/testing/fakellm"
)

// Opt in with two locally built binaries. See tools/perf/README.md.
// Do not use environment variables to select programs for a normal test run.
var (
	beforeCLI         = flag.String("instances-before", "", "baseline uah binary")
	afterCLI          = flag.String("instances-after", "", "candidate uah binary")
	groupSize         = flag.Int("instances", 4, "number of concurrent processes (1-64)")
	logSizeName       = flag.String("instances-size", "medium", "synthetic history size")
	instanceTransport = flag.String("instances-transport", "openai", "loopback model (openai, codex-http or codex-ws)")
)

func TestConcurrentInstances(t *testing.T) {
	if *beforeCLI == "" && *afterCLI == "" {
		t.Skip("pass -instances-before and -instances-after to compare local binaries")
	}
	require.Contains(t, []string{"darwin", "linux"}, runtime.GOOS)
	require.Contains(t, []string{"openai", "codex-http", "codex-ws"}, *instanceTransport)
	require.GreaterOrEqual(t, *groupSize, 1)
	require.LessOrEqual(t, *groupSize, 64)
	for _, binary := range []string{*beforeCLI, *afterCLI} {
		require.True(t, filepath.IsAbs(binary), "use an absolute path for each binary")
		require.FileExists(t, binary)
	}
	size := slices.IndexFunc(Sizes, func(s Size) bool { return s.Name == *logSizeName })
	require.NotEqual(t, -1, size, "choose small, medium or large")

	isolateFixture(t)
	root := t.TempDir()
	tmpl, err := Record(t.Context(), filepath.Join(root, "record"))
	require.NoError(t, err)
	e, err := NewEnv(filepath.Join(root, "seed"))
	require.NoError(t, err)
	fx, err := tmpl.Build(e, Sizes[size])
	e.Close()
	require.NoError(t, err)

	order := []string{"after", "before", "before", "after", "before", "after", "after", "before"}
	if testing.Short() {
		order = order[:2]
	}
	results := make(map[string][]instanceSample)
	var expected []string
	for i, label := range order {
		bin := *beforeCLI
		if label == "after" {
			bin = *afterCLI
		}
		if !t.Run(fmt.Sprintf("group-%d", i+1), func(t *testing.T) {
			// Absolute paths are part of the prompt. Reuse the name, never the contents.
			dir := filepath.Join(root, "workers")
			t.Cleanup(func() { require.NoError(t, os.RemoveAll(dir)) })
			sample, digests := measureInstances(t, bin, e.Root, dir, fx.SessionID)
			if expected == nil {
				expected = digests
			}
			require.Equal(t, expected, digests, "request bodies changed across groups")
			sample.Build, sample.Records = label, fx.Records
			results[label] = append(results[label], sample)
			row, err := json.Marshal(sample)
			require.NoError(t, err)
			t.Logf("instances %s", row)
		}) {
			return
		}
	}
	for _, label := range []string{"before", "after"} {
		if len(results[label]) == 0 { // a subtest filter excluded this build
			continue
		}
		var idle, peak, second, cpu []float64
		for _, s := range results[label] {
			idle = append(idle, s.FinalMiB)
			peak = append(peak, s.SecondPeakMiB)
			second = append(second, s.SecondMS)
			cpu = append(cpu, s.CPUMS)
		}
		t.Logf("%s (%d groups of %d) median final %.1f MiB, second peak %.1f MiB, second turn %.1f ms, total CPU %.1f ms",
			label, len(idle), *groupSize, middle(idle), middle(peak), middle(second), middle(cpu))
	}
}

func middle(values []float64) float64 {
	slices.Sort(values)
	return (values[(len(values)-1)/2] + values[len(values)/2]) / 2
}

// Memory is the sum across the same group of still-open children in MiB.
// CPU includes startup and shutdown. It excludes the parent and model server.
type instanceSample struct {
	Build, Transport                               string
	N, Records, WireBytes, SecondBytes             int
	OpenMiB, IdleMiB, FinalMiB                     float64
	FirstMS, FirstPeakMiB, SecondMS, SecondPeakMiB float64
	CPUMS                                          float64
}

type instance struct {
	model *fakellm.Server
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *bufio.Reader
}

func startInstance(t *testing.T, ctx context.Context, bin, dir, id string) instance {
	t.Helper()
	// Each model numbers its own replies. A shared server makes the next
	// request depend on which worker reached the server first.
	reply := fakellm.Reply{Text: "group-ok", InputTokens: 100}
	model := fakellm.New(t, reply, reply)
	model.Light, model.HashBodies = true, true
	home := filepath.Join(dir, "home")
	cmd := exec.CommandContext(ctx, bin, "exec", "--stdin", "-q", "-s", id)
	cmd.Dir = filepath.Join(dir, "workspace")
	cmd.Env = []string{
		"PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
		"SHELL=/bin/sh", "LANG=en_US.UTF-8", "GOMAXPROCS=2",
		"HOME=" + home, "CODEX_HOME=" + filepath.Join(home, ".codex"), "TMPDIR=" + dir,
		"UAH_HOME=" + filepath.Join(home, ".uah"), "UAH_LLM_MODEL=gpt-6-sol", "UAH_LLM_BASE_URL=" + model.URL,
	}
	if *instanceTransport == "openai" {
		cmd.Env = append(cmd.Env, "UAH_LLM_PROVIDER=openai", "OPENAI_API_KEY=fixture")
	} else {
		cmd.Env = append(cmd.Env, "UAH_LLM_PROVIDER=openai-codex", "OPENAI_CODEX_ACCESS_TOKEN=fixture", "OPENAI_CODEX_ACCOUNT_ID=fixture")
		model.WebSocket = *instanceTransport == "codex-ws"
		config := fmt.Sprintf("responses_websocket = %t\n", model.WebSocket)
		require.NoError(t, os.WriteFile(filepath.Join(home, ".uah", "config.toml"), []byte(config), 0o600))
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	return instance{model, cmd, in, bufio.NewReader(out)}
}

func measureInstances(t *testing.T, bin, seed, root, id string) (instanceSample, []string) {
	t.Helper()
	n := *groupSize
	paths := make([]string, n)
	for i := range paths {
		paths[i] = filepath.Join(root, fmt.Sprintf("p%02d", i))
		require.NoError(t, os.CopyFS(paths[i], os.DirFS(seed)))
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	group := make([]instance, len(paths))
	for i, dir := range paths {
		group[i] = startInstance(t, ctx, bin, dir, id)
	}
	time.Sleep(time.Second)
	s := instanceSample{N: len(group), Transport: *instanceTransport, OpenMiB: groupMemory(t, group)}
	s.FirstMS, s.FirstPeakMiB = submitGroup(t, group, "one")
	time.Sleep(memorySettle)
	s.IdleMiB = groupMemory(t, group)
	for _, child := range group {
		require.Len(t, child.model.Arrivals(), 1)
	}
	s.SecondMS, s.SecondPeakMiB = submitGroup(t, group, "two")
	time.Sleep(memorySettle)
	s.FinalMiB = groupMemory(t, group)

	for _, child := range group {
		require.NoError(t, child.in.Close())
	}
	digests := make([]string, 0, 2*n)
	for _, child := range group {
		first, second := child.finish(t, &s)
		digests = append(digests, first, second)
	}

	return s, digests
}

// finish checks that this worker used the selected transport for both
// prompts. Compare hashes by worker and turn, independent of arrival order.
func (child instance) finish(t *testing.T, s *instanceSample) (string, string) {
	t.Helper()
	_, err := child.out.ReadByte()
	require.ErrorIs(t, err, io.EOF, "unexpected trailing output")
	require.NoError(t, child.cmd.Wait())
	state := child.cmd.ProcessState
	s.CPUMS += ms(state.UserTime() + state.SystemTime())
	a := child.model.Arrivals()
	require.Len(t, a, 2)
	switch s.Transport {
	case "codex-ws":
		require.Positive(t, a[0].Socket)
		require.Equal(t, a[0].Socket, a[1].Socket)
		require.Equal(t, "resp-1", a[1].Previous)
	case "codex-http":
		require.Equal(t, "zstd", a[0].Encoding)
		require.Equal(t, "zstd", a[1].Encoding)
	default:
		require.Zero(t, a[0].Socket+a[1].Socket)
		require.Empty(t, a[0].Encoding+a[1].Encoding)
	}
	s.WireBytes += a[0].Bytes + a[1].Bytes
	s.SecondBytes += a[1].Bytes
	require.NotEmpty(t, a[0].BodySHA256)
	require.NotEmpty(t, a[1].BodySHA256)

	return a[0].BodySHA256, a[1].BodySHA256
}

func groupMemory(t *testing.T, group []instance) float64 {
	t.Helper()
	var bytes uint64
	for _, child := range group {
		n := osMemory(child.cmd.Process.Pid)
		require.NotZero(t, n, "child exited or OS memory reading unavailable")
		bytes += n
	}

	return float64(bytes) / (1 << 20)
}

// Send to every CLI before waiting for any answer. Peak samples can miss
// short spikes. Keep the final idle reading separate from the sampled peak.
func submitGroup(t *testing.T, group []instance, text string) (float64, float64) {
	t.Helper()
	started := time.Now()
	answers := make(chan string, len(group))
	for _, child := range group {
		_, err := fmt.Fprintln(child.in, text)
		require.NoError(t, err)
		go func() {
			answer, _ := child.out.ReadString('\n')
			answers <- answer
		}()
	}
	peak := groupMemory(t, group)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for left := len(group); left > 0; {
		select {
		case answer := <-answers:
			require.Equal(t, "group-ok\n", answer)
			left--
		case <-tick.C:
			peak = max(peak, groupMemory(t, group))
		}
	}

	return ms(time.Since(started)), peak
}
