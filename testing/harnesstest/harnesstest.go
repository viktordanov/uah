// Package harnesstest sets up isolated uagent environments for tests: the
// fake runner from uagent, the real uah-core-runner, an engine that
// spawns either (RunnerEngine), a workspace, a state directory, and Codex
// credentials that pass preflight.
package harnesstest

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var (
	buildOnce sync.Once
	buildPath string
	errBuild  error

	runnerOnce sync.Once
	runnerPath string
	errRunner  error

	builtOnce sync.Once
	builtRoot string
	errBuilt  error
	mainRan   atomic.Bool
)

// Main runs a package's tests and then removes the binaries RealRunner,
// FakeRunner, and MCPServer built for them. They are shared by every test
// in the binary, so no test's cleanup can remove them. A package that
// calls one of them calls Main, or IsolatedMain, which calls it, from
// TestMain; they fail its tests otherwise, rather than leave the
// binaries in the temporary directory:
//
//	func TestMain(m *testing.M) { os.Exit(harnesstest.Main(m)) }
func Main(m *testing.M) int {
	mainRan.Store(true)
	defer func() {
		if builtRoot != "" {
			_ = os.RemoveAll(builtRoot)
		}
	}()

	return m.Run()
}

// built is the path of a binary named name in the test binary's own
// directory for them, which Main removes when the tests end.
func built(name string) (string, error) {
	if !mainRan.Load() {
		return "", errors.New("call harnesstest.Main or IsolatedMain from TestMain, which removes the binaries it builds")
	}
	builtOnce.Do(func() {
		builtRoot, errBuilt = os.MkdirTemp("", "uah-testbin")
	})
	if errBuilt != nil {
		return "", errBuilt
	}

	return filepath.Join(builtRoot, name), nil
}

// RealRunner builds uah-core-runner at the version in go.mod once per
// test binary and returns its path.
func RealRunner(tb testing.TB) string {
	tb.Helper()
	runnerOnce.Do(func() {
		runnerPath, errRunner = built("uah-core-runner")
		if errRunner != nil {
			return
		}
		build := exec.CommandContext(context.Background(), "go", "build", "-o", runnerPath, "github.com/viktordanov/uah-core/cmd/uah-core-runner")
		if out, err := build.CombinedOutput(); err != nil {
			errRunner = fmt.Errorf("build uah-core-runner: %w\n%s", err, out)
		}
	})
	require.NoError(tb, errRunner)

	return runnerPath
}

// realHome is HOME when the test binary started, before any test changed it.
var realHome = os.Getenv("HOME")

// FakeRunner builds uagent's fake runner once per test binary and returns its path.
func FakeRunner(tb testing.TB) string {
	tb.Helper()
	buildOnce.Do(func() {
		buildPath, errBuild = built("fakerunner")
		if errBuild != nil {
			return
		}
		build := exec.CommandContext(context.Background(), "go", "build", "-o", buildPath, "github.com/viktordanov/uah-core/run/testing/fakerunner")
		// A test may point HOME at a temporary directory; the build keeps the
		// real one, so Go's module cache (read-only files) stays out of it.
		build.Env = append(os.Environ(), "HOME="+realHome)
		out, err := build.CombinedOutput()
		if err != nil {
			errBuild = fmt.Errorf("build fakerunner: %w\n%s", err, out)
		}
	})
	require.NoError(tb, errBuild)

	return buildPath
}

// Env is one isolated setup.
type Env struct {
	StateDir  string
	Workspace string
	CodexHome string
	Capture   string
}

// NewEnv creates the directories and a Codex token valid for a day, with
// an account ID, so both uagent's preflight and the Codex client accept it.
func NewEnv(tb testing.TB) *Env {
	tb.Helper()
	root := tb.TempDir()
	e := &Env{
		StateDir:  filepath.Join(root, "state"),
		Workspace: filepath.Join(root, "workspace"),
		CodexHome: filepath.Join(root, "codex"),
		Capture:   filepath.Join(root, "capture"),
	}
	for _, dir := range []string{e.Workspace, e.CodexHome, e.Capture} {
		require.NoError(tb, os.MkdirAll(dir, 0o700))
	}
	claims := `{"exp":` + strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10) +
		`,"https://api.openai.com/auth":{"chatgpt_account_id":"acct-test"}}`
	auth := `{"tokens":{"access_token":"x.` + base64.RawURLEncoding.EncodeToString([]byte(claims)) + `.y"}}`
	require.NoError(tb, os.WriteFile(filepath.Join(e.CodexHome, "auth.json"), []byte(auth), 0o600))

	return e
}

// Getenv serves CODEX_HOME for harness.Config.Getenv.
func (e *Env) Getenv(key string) string {
	if key == "CODEX_HOME" {
		return e.CodexHome
	}

	return ""
}
