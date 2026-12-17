package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/viktordanov/uah/internal/approval"
)

// Use the runtime packaged with the desktop app. Never execute commands
// from a project, cached MCP manifest, PATH, or a model-supplied argument.
func computerRuntime() (string, error) {
	if runtime.GOOS != "darwin" {
		return "", errors.New("computer use requires macOS")
	}
	return selectComputerRuntime("/Applications/ChatGPT.app/Contents/Resources/cua_node",
		"/Applications/Codex.app/Contents/Resources/cua_node")
}

// Check the whole bundle before selecting it. Never mix a plugin from one
// installation with a CLI or a native notifier from another.
func selectComputerRuntime(roots ...string) (string, error) {
	for _, root := range roots {
		if !computerExecutable(root+"/bin/node") || !computerExecutable(root+"/bin/node_repl") ||
			!computerFile(root+computerScript) || !computerExecutable(root+bundledNotifier) {
			continue
		}
		if _, err := computerCLI(root); err == nil {
			return root, nil
		}
	}

	return "", errors.New("install or update ChatGPT or Codex with the complete unified Computer Use runtime in /Applications")
}

const computerScript = "/lib/node_modules/@oai/cua-repl/bin/cua-repl.mjs"

func computerFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func computerExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// CheckComputer checks the packaged launcher without starting the plugin.
func CheckComputer() error {
	_, err := computerRuntime()
	return err
}

// NewComputerWithServer lets engine integration tests run the same
// permission protocol against an in-memory server without a Mac launcher.
func NewComputerWithServer(run context.Context, sessionID string, confirm approval.Ask, server *sdk.Server) *Computer {
	c := NewComputer(run, sessionID, confirm, nil)
	c.launch = func() (*computerLaunch, error) {
		client, peer := sdk.NewInMemoryTransports()
		if _, err := server.Connect(run, peer, nil); err != nil {
			return nil, err
		}

		return &computerLaunch{transport: client, release: func(context.Context, string, string) error { return nil }}, nil
	}

	return c
}

// An MCP connection and its native turn notifier must come from the same
// installation. The notifier is only used for turns that accessed an app.
type computerLaunch struct {
	transport sdk.Transport
	release   func(context.Context, string, string) error
	requests  atomic.Uint64
	formsMu   sync.Mutex
	forms     map[jsonrpc.ID]bool
}

// Connect bounds writes on the private connection, including initialization
// and the final hook. The SDK checks context before writing, but a full
// stdin pipe can then block synchronously while Computer.Call holds its lock.
func (l *computerLaunch) Connect(ctx context.Context) (sdk.Connection, error) {
	conn, err := l.transport.Connect(ctx)
	if err != nil {
		return nil, err
	}

	return computerConnection{conn, l}, nil
}

type computerConnection struct {
	sdk.Connection

	*computerLaunch
}

// The SDK decodes forms asynchronously and the handler has no request ID.
// A new attempt cannot own the handler until every preceding form has
// produced a response, including forms rejected during schema validation.
func (l *computerLaunch) beginAttempt(active *atomic.Pointer[computerCall], call *computerCall) bool {
	l.formsMu.Lock()
	defer l.formsMu.Unlock()
	if len(l.forms) != 0 {
		return false
	}
	active.Store(call)

	return true
}

// Count plugin requests before SDK validation. Even an invalid form
// or a request handled entirely by the SDK rules out an idle retry.
func (c computerConnection) Read(ctx context.Context) (jsonrpc.Message, error) {
	msg, err := c.Connection.Read(ctx)
	if req, ok := msg.(*jsonrpc.Request); ok && req.IsCall() {
		c.requests.Add(1)
		if req.Method == "elicitation/create" {
			c.formsMu.Lock()
			if c.forms == nil {
				c.forms = make(map[jsonrpc.ID]bool)
			}
			if c.forms[req.ID] {
				c.formsMu.Unlock()
				return nil, errors.New("duplicate desktop permission request")
			}
			c.forms[req.ID] = true
			c.formsMu.Unlock()
		}
	}

	return msg, err
}

// Only action requests carry a callback, never initialization or cleanup.
type computerDispatchKey struct{}

func (c computerConnection) Write(ctx context.Context, msg jsonrpc.Message) error {
	// This deadline covers only handing bytes to the plugin, not execution
	// or the time the user takes to approve. Close unblocks the pipe without
	// needing the action lock and reaps the private process group.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	// The handler has returned by now. Retire before writing because the
	// peer can answer the tool request before this write returns.
	if resp, ok := msg.(*jsonrpc.Response); ok {
		c.formsMu.Lock()
		delete(c.forms, resp.ID)
		c.formsMu.Unlock()
	}
	err := c.Connection.Write(ctx, msg)
	stop()
	if req, ok := msg.(*jsonrpc.Request); err == nil && ok && req.Method == "tools/call" {
		if report, _ := ctx.Value(computerDispatchKey{}).(func()); report != nil {
			report()
		}
	}

	return err
}

// The SDK's CommandTransport owns only the launcher. Keep the leader
// unreaped until its group has been signaled, so the group ID cannot be
// recycled while we shut down node_repl and the Codex CLI.
type computerProcess struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

func (p *computerProcess) Connect(ctx context.Context) (sdk.Connection, error) {
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	p.stdin, err = p.cmd.StdinPipe()
	if err != nil {
		_ = stdout.Close()
		return nil, err
	}
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	// IOTransport closes the writer exactly once. Wait closes stdout.
	return (&sdk.IOTransport{Reader: io.NopCloser(stdout), Writer: p}).Connect(ctx)
}

func (p *computerProcess) Write(data []byte) (int, error) { return p.stdin.Write(data) }

func (p *computerProcess) Close() error {
	// Normal shutdown already sent turn_ended and the native notification.
	// Kill before closing the pipes: a writer may be blocked on a full pipe.
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		err = nil
	}
	_ = p.stdin.Close()
	_ = p.cmd.Wait()

	return err
}

func computerTransport(changeable func(string) bool) (*computerLaunch, error) {
	root, err := computerRuntime()
	if err != nil {
		return nil, err
	}

	return bundledComputer(root, changeable)
}

// Keep child processes on the same release as the desktop plugin. Older
// bundles ship Resources/codex instead of the codex-cli package.
func computerCLI(root string) (string, error) {
	dir := filepath.Dir(root)
	for _, path := range []string{filepath.Join(dir, "codex-cli", "bin", "codex"), filepath.Join(dir, "codex")} {
		if computerExecutable(path) {
			return path, nil
		}
	}

	return "", errors.New("computer use cannot find the Codex CLI in the desktop app; update ChatGPT or Codex")
}

const (
	computerNotifier = "/Contents/SharedSupport/SkyComputerUseClient.app/Contents/MacOS/SkyComputerUseClient"
	bundledNotifier  = "/lib/node_modules/@oai/sky/Codex Computer Use.app" + computerNotifier
	computerPipe     = "Library/Group Containers/2DC432GLL2.com.openai.sky.CUAService/IPC/computeruse.sock"
)

// The native client can locate its parent service by app path. Prefer the
// installed copy only when it matches the trusted desktop bundle exactly.
func computerNotifierPath(root, service string, changeable func(string) bool) (string, error) {
	bundled := root + bundledNotifier
	if changeable(bundled) {
		return "", fmt.Errorf("computer use refused: the session can modify %s", bundled)
	}
	if !computerExecutable(bundled) {
		return "", errors.New("computer use cannot find the native turn notifier; update ChatGPT or Codex")
	}
	installed := service + computerNotifier
	if service != "" && !changeable(installed) && matchingNotifier(bundled, installed) {
		return installed, nil
	}

	return bundled, nil
}

func matchingNotifier(bundled, installed string) bool {
	digest := func(path string) (string, error) {
		f, err := os.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		h := sha256.New()
		_, err = io.Copy(h, f)

		return string(h.Sum(nil)), err
	}
	if info, err := os.Lstat(installed); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return false
	}
	want, err := digest(bundled)
	if err != nil {
		return false
	}
	got, err := digest(installed)

	return err == nil && got == want
}

func bundledComputer(root string, changeable func(string) bool) (*computerLaunch, error) {
	cli, err := computerCLI(root)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(home) {
		return nil, errors.New("computer use requires an absolute home directory")
	}
	codex := os.Getenv("CODEX_HOME")
	if codex == "" {
		codex = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(codex) {
		return nil, errors.New("computer use requires an absolute CODEX_HOME")
	}
	sqlite := os.Getenv("CODEX_SQLITE_HOME")
	if sqlite == "" {
		sqlite = codex
	}
	if !filepath.IsAbs(sqlite) {
		return nil, errors.New("computer use requires an absolute CODEX_SQLITE_HOME")
	}
	service := filepath.Join(codex, "computer-use", "Codex Computer Use.app")
	pipe := filepath.Join(home, computerPipe)
	modules := root + "/lib/node_modules"
	for _, path := range []string{root, root + "/bin/node", root + "/bin/node_repl", root + computerScript, modules, codex, service, sqlite, cli, filepath.Dir(cli), pipe} {
		if changeable(path) {
			return nil, fmt.Errorf("computer use refused: the session can modify %s", path)
		}
	}
	if info, err := os.Stat(service); err != nil || !info.IsDir() {
		return nil, errors.New("enable Computer Use in the desktop app first: Codex Computer Use.app is missing")
	}
	if _, err := computerNotifierPath(root, "", changeable); err != nil {
		return nil, err
	}
	cmd := exec.Command(root+"/bin/node", root+computerScript) //nolint:gosec,noctx // fixed bundle paths; computerProcess owns the process
	cmd.Dir = root
	env := []string{
		"PATH=" + filepath.Dir(cli) + ":/usr/bin:/bin:/usr/sbin:/sbin", "TMPDIR=" + os.TempDir(),
		"CODEX_HOME=" + codex, "CODEX_SQLITE_HOME=" + sqlite, "CODEX_CLI_PATH=" + cli,
		"CUA_REPL_ENABLED_SURFACES=computer", "CUA_REPL_NODE_REPL_PATH=" + root + "/bin/node_repl",
		// The packaged banner imports @oai/cua; its Sky service must
		// resolve from the same bundle, never the workspace's node_modules.
		"NODE_REPL_NODE_MODULE_DIRS=" + modules, "NODE_REPL_TRUSTED_CODE_PATHS=" + modules,
		"SKY_CUA_SERVICE_PATH=" + service,
	}
	// node_repl can answer app prompts from Codex's saved macOS approvals
	// under HOME. uah needs the actual form (bundle ID, warning and scopes)
	// on every action. Use macOS's empty home only for the REPL, and point
	// it at the same native service it would have found under the real home.
	cmd.Env = append([]string{"HOME=/var/empty", "SKY_CUA_SERVICE_NATIVE_PIPE_PATH=" + pipe}, env...)

	return &computerLaunch{
		transport: &computerProcess{cmd: cmd},
		release: func(ctx context.Context, threadID, turnID string) error {
			notifier, err := computerNotifierPath(root, service, changeable)
			if err != nil {
				return err
			}
			// Codex's agent-turn-complete payload. The helper needs the
			// turn identity, never the user's messages or the model reply.
			payload, err := json.Marshal(map[string]any{
				"type": "agent-turn-complete", "thread-id": threadID, "turn-id": turnID,
				"client": implementation.Name, "cwd": root, "input-messages": []string{}, "last-assistant-message": nil,
			})
			if err != nil {
				return err
			}
			end := exec.CommandContext(ctx, notifier, "turn-ended", string(payload)) //nolint:gosec // fixed, checked app bundle path
			end.Dir, end.Env = root, append([]string{"HOME=" + home}, env...)

			return end.Run()
		},
	}, nil
}
