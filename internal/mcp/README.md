<!-- memoria:section id="overview" files="manager.go config.go names.go" -->
# internal/mcp: MCP servers for the embedded engine

<!-- memoria:export id="summary" -->
uah runs the MCP servers in `[mcp_servers]` (Codex's format) on the embedded engine through the official Go SDK: stdio and streamable HTTP servers, their tools offered as `mcp__<server>__<tool>` and called without blocking the agent, Codex's resource tools, prompts as `/mcp__<server>__<prompt>` and resources as `@server:uri` in the composer (Claude Code's), restarts with backoff, tool list changes applied at the next run, Codex's approval modes, OAuth logins with `uah mcp login` kept in the OS keyring and picked up by a running session, and `uah mcp` to list, add, remove, and approve servers.
<!-- /memoria:export -->

This package owns everything MCP that is not engine or UI wiring: the configuration, starting and watching servers, naming and calling tools, OAuth, stored logins, and editing the configuration file for `uah mcp add` and `remove`. The embedded engine, `internal/app`, `cmd/uah`, and the TUI use it through a small surface: `Manager` (`RunCatalog`, `Tools`, `Started`, `Call`, `Status`, `Close`; `ListResources`, `ListResourceTemplates`, `ReadResource`, `Resources`; `Prompts`, `GetPrompt`), `Mentions`, `ResourceBlock`, `WithoutResources`, `SubmissionText`, `PathText`, `PromptText`, `SplitArgs`, `Login`, `Logout`, `AuthStatusOf`, `AddServer`, `RemoveServer`, and `SetApproval`.

1. [Lifecycle of a server](#lifecycle-of-a-server)
2. [How a call flows](#how-a-call-flows)
3. [Codex desktop connection](#codex-desktop-connection)
4. [Resources and prompts](#resources-and-prompts)
5. [Approvals](#approvals)
6. [Authorization](#authorization)
7. [Configuration and Codex](#configuration-and-codex)
8. [Extending](#extending)

Behavior follows Codex (openai/codex rust-v0.156.1) unless the runner (uah-core v0.9.1) forces a difference; the decisions and the validation are in [the MCP design record](../../docs/design/mcp.md).
<!-- /memoria:section -->

<!-- memoria:section id="lifecycle" files="manager.go catalog.go server.go status.go transport.go stderr.go" -->
## Lifecycle of a server

An interactive session starts all enabled servers in the background. A headless run starts only those its role and tool policy can use. Each server connects on its own goroutine and lists its tools and prompts within `startup_timeout_sec` (default 30 s). Its state goes from `starting` to `ready`, `failed` or `needs_login`. A disabled server stays `disabled`. A server that stopped can be `restarting`.

The engine calls `Manager.RunCatalog` once per run. It waits for the required servers in scope and for servers the request names. All other eligible servers share one 250 ms grace period, including time spent waiting for required servers. A slow connection keeps starting after that deadline. Each completed dial wakes waiting runs. If a login changed while the first connection was starting, the run checks it once and any optional retry shares the same deadline. The run takes a snapshot of ready servers and tools, reports the pending names and uses the same snapshot for every model request and bridge call. Later runs pick up new arrivals. A failed required server in scope prevents the run from starting. `Tools` and `Started` still wait for all initial connections for diagnostics and interactive startup reports.

A stdio server gets only Codex's basic variables (`HOME`, `PATH`, `USER`, and a few more), then `env_vars` by name, then `env`, and runs in `cwd` or the workspace. Its standard error is logged a line at a time ("MCP server stderr", with the server's name) and never reaches the screen. An HTTP server gets `http_headers`, `env_http_headers`, and the bearer token from `bearer_token_env_var`. These headers go only to the server's origin (its scheme, host, and port), and the client follows a redirect only within that origin, as Codex's does: a redirect to another host, another port, or from https to http fails the request before anything is sent there, so neither the configured headers nor the OAuth token or session ID the SDK sets reach another origin (`serverClient`, `sameOriginRedirect`).

A goroutine watches each connection (`watch`, then `stopped`). When a stdio server exits or an HTTP server goes away, the server becomes `restarting` and `restart` connects it again after `Options.RestartDelay` (1 s), doubling to at most 30 s, at most `MaxRestarts` (5) times in a row; a server that ran for a minute before it stopped starts the count again. Codex leaves such a server failed. An active run keeps its tools while the server restarts, and a call waits for the restart. A new run applies the same readiness rules to restarts as to initial connections. After the last failed attempt or the fifth restart in a row, the server becomes `failed`. Diagnostics retain its last tool list and the reason. A restart that gets a 401 makes the server `needs_login`. An HTTP server that forgot its session (404) gets a new session on the next call. `notifications/tools/list_changed` refreshes the list (`relist`) and invalidates the cached definitions for the next run. `notifications/prompts/list_changed` lists the prompts again. `Close` stops every server for good; the SDK closes a stdio server's standard input and waits up to 5 s before stopping it. After `Close`, `Start` does nothing, `Tools` fails with `ErrClosed`, and `Status` and `Started` report nothing; the closed state is set under the lock that `Start` checks, so a start that races with `Close` cannot reconnect a server.

A manager belongs to one engine, which `internal/app` builds for each session it sets up. An interactive session connects the servers as it opens: the embedded engine's `StartMCP` calls `Started`, which waits like `Tools` and reports each server with its `required` key, or nothing when the manager closed meanwhile. A late report from a closed session therefore never starts its servers again. Later runs, `/clear`, and subagents on that engine use the same connections. The TUI's `/new` and `/resume` close the session, and with it the engine, before they set up the next one from the configuration, which may name other servers for another workspace: the servers reconnect once, and two connections to a server are never open at once. This follows Codex, where each session has its own MCP connection manager.
<!-- /memoria:section -->

<!-- memoria:section id="calls" files="call.go result.go names.go" -->
## How a call flows

1. The embedded engine's registry offers each tool from `Manager.RunCatalog` under its qualified name: `mcp__<server>__<tool>`, each part cut to `[A-Za-z0-9_]`, at most 64 characters, with 12 hex digits of a SHA-1 when a name is too long or collides (`Qualify`, in server and tool order). Such a name follows the tool list: after a change, the plain name can go to the other tool of a collision, so a tool policy authorizes MCP tools by their server and raw name instead ([tool policy](../../docs/configuration.md#4-tool-policy)).
2. When the model calls one, the engine's translator checks that the arguments are a JSON object, applies the approval mode, and submits a runner remote job (plan `uah.mcp_call`) instead of running the call itself, so the coordinator never waits on a server.
3. The engine's remote job handler calls `Manager.Call` on its own goroutine. A server without `supports_parallel_tool_calls` takes one call at a time; `tool_timeout_sec` (default 300 s) starts when the call is made, so it also bounds the wait for the server's turn and for a restart or reconnect under way (`await`).
4. `send` sends `tools/call` through the SDK. When the request never reached the server, it is sent once more: on a new session after a 404, or after the restart when the connection had already ended. A call in flight when the server stopped fails and is not repeated. A canceled job cancels the call's context, and the SDK tells the server.
5. `convert` turns the result into text and images, as Codex does: structured content replaces the content as JSON text, images become `data:` URLs, and `isError` fails the job with the text. The runner bounds the text (40,000 characters, head and tail) before the model sees it.

A job that was still running when uah stopped fails as interrupted on resume instead of calling the tool twice.
<!-- /memoria:section -->

<!-- memoria:section id="computer" files="computer.go computer_action.go computer_schema.go computer_result.go computer_launch.go" -->
## Codex desktop connection

The integration was checked with ChatGPT for macOS 26.1209.41427 and its `unified-computer-use` plugin 26.1120.50957. The runtime paths and permission forms belong to that desktop release and can change independently of the Codex CLI.

`--computer-use` opts the main TUI into a private MCP connection on macOS. `computer_launch.go` starts the packaged `cua_repl` on the first call, with only the computer surface enabled. It keeps one connection per run, sends `turn_ended` on close, and never reconnects or retries actions. Only `computer_use` is offered, not the plugin's JavaScript console. The tool description carries confirmation guidance across context resets. uah keeps the plugin's confirmation policy when stripping its JavaScript manual from the first result. `computer_result.go` requires actual tree text or nonempty image data before recording an observation.

`computer_schema.go` lists the fields and expected plugin permission for each action. It builds the model's schema and validates each call against the selected action. `computer_action.go` pairs approval text with fixed Mac methods and serializes arguments as JSON. It supports app discovery, the accessibility tree and screenshot separately or together, clicks with button, count, chord and hold options, drag, scroll by pages, key chords with optional hold time, typing, paste, text selection, setting values and secondary accessibility actions. To extend it, check the bundled Mac method and permission name, then exercise the call and its approval in `TestComputerMacActions`.

`inspect_screenshot` pairs the tree and image from the same observation. On first use, the plugin also emits a tree while binding the app. A per-call marker separates that older tree from the paired state. uah asks for changes only when the previous observation delivered a tree for the same app. A screenshot alone discards any initial binding tree and resets that baseline. A tree that exceeds the runner’s text budget after including the confirmation policy also resets it. A click sequence allows up to ten clicks and 90 seconds of combined hold time within the two-minute call limit.

One `type` action covers the entire text. uah asks once, then sends sequential writes of about 8 KiB, keeping grapheme clusters together. Each write must match the same approved app and warning. If any write fails, even for short text, uah stops, reports possible partial input on the final error line and requires another inspection before accepting input. It never retries the text or submits the remaining writes. `paste` and `set_value` each use one write and require another inspection on failure.

The private connection closes if a pipe write is canceled or stalls for five seconds. This keeps a blocked write from holding up native cleanup. A separate two-minute budget covers startup and execution, including all writes, and pauses while waiting for app approval. `computer_launch.go` starts the launcher in its own process group. Closing the connection stops that group before reaping the launcher, including when a pipe stalls.

The plugin gets the Codex CLI from the same application bundle, plus the Codex home and database location. The native service can run separately under macOS. If it reports an app-server exit, the connection stops accepting actions for that run, so a change of target won't prompt the user again.

The REPL hook (`Stop` or `Interrupt`) and the native service have separate lifetimes. After a run attempts an app action, `Computer.Close` also calls `SkyComputerUseClient turn-ended` with that run's thread and turn IDs. It waits up to three seconds for this notification, even if the run was canceled or the REPL hook failed. The client installed alongside the running service is preferred when its bytes match the app bundle; otherwise uah uses the bundled client. Discovery alone doesn't start the notifier. `TestComputerInterruptedCleanup` checks cancellation and failure without interacting with the desktop.

The embedded engine checks the tool policy. An inspection or screenshot resolves the app through the plugin's permission form. Without accepted app access, uah discards plugin content and RPC errors, including partial observations. Every permission request checks the enclosing run for cancellation, even on a repeated prompt. A failed capture discards preliminary app state and images, keeping the final diagnostic only when a marker separates it from preliminary state. Without that marker, including every failed plain inspection, uah reports a local error. A failed observation RPC closes the connection and asks for a new run, even if it failed before consent. A declined permission has its own diagnostic. Only a successful observation establishes the target for subsequent input. A successful clear or compaction requires another inspection or screenshot. It resets the diff baseline without revoking app grants. An app list, tree or screenshot still in flight at reset is discarded before it can enter the new context. A reset or the end of the plugin request withdraws any unanswered approval so a late answer cannot create a grant. uah checks for that reset after approval, before each write and when answering plugin permission requests, so it stops the remaining writes of a long passage. Before sending any input, `computer.go` asks the session using the observed bundle ID. It checks the plugin's form against that decision without prompting twice. uah remembers grants and answers each plugin request for one action so hooks and revocation keep working. Listing apps asks once per call, before launch. Submission binds the job to the current desktop context. A worker delayed past a reset stops before consent or launch. The connection reports dispatch only after the first successful action write, once even for a long passage. A hook may deny but cannot approve for the user. The connection is outside `Manager`, so `/mcp`, `uah tool` and configured servers never see it. `TestComputerProtocol` uses an in-memory server, and `TestEmbedded_ComputerUseConsent` checks the session path without opening a desktop connection.

<!-- /memoria:section -->

<!-- memoria:section id="resources" files="resources.go prompts.go mention.go" -->
## Resources and prompts

Resources reach the model through Codex's tools: `ListResources`, `ListResourceTemplates`, and `ReadResource` return what `list_mcp_resources`, `list_mcp_resource_templates`, and `read_mcp_resource` print, as JSON with each entry's `server` beside the server's fields. With a server, one page from a cursor; without one, every ready server that offers resources, all pages, a failing one logged and left out. A request goes through `request` and `send`, so it waits for a restart and retries like a tool call, within `tool_timeout_sec`. The model and the bridge can read or list only the servers in that run's ready set. A user who submits `@server:uri` while the session is opening waits for that server even if background startup has yet to begin.

Resources reach the user as Claude Code's mentions: `Resources` lists them for the composer's "@" menu, `Mentions` matches the longest configured server name before the URI in `@server:uri` (including names with a slash or colon), and `ResourceBlock` turns a read resource into a `<resource server uri mimeType>` block, calling `Attach` for an image so the message carries it. `SubmissionText` keeps the words before the first resource block or resource link for startup and skill selection. `PathText` also masks each recognized resource mention for directory discovery. It preserves byte counts for replay and leaves ordinary file references such as `@api/main.go:12` intact. On reopening, the first attachment header can identify a server no longer configured. Later headers might be part of a resource body, so discovery ignores them. This includes prompts that start with a resource and assistant-prefixed messages. It preserves trailing newlines in the preceding message and drops image tags. Prompt links use the same resource marker with quoted name and URI fields. The older standalone `[resource name: URI]` format is also recognized. Markdown links such as `[resource guide](README.md)` stay in the request. Resource bodies can contain their own closing tags, so selection stops at the first marker even when later prompt messages follow. `WithoutResources` takes the blocks off a message again for the auto-reviewer, which counts the user's messages as the user's words.

Prompts are Claude Code's slash commands: `Prompts` names each ready server's prompts as tools are named (`mcp__<server>__<prompt>`), `SplitArgs` splits the typed arguments with quotes, `GetPrompt` fills them in order (the last takes the rest; a missing required one is an error with the usage), and `PromptText` turns the result into one user message.
<!-- /memoria:section -->

<!-- memoria:section id="approvals" files="config.go manager.go approve.go" -->
## Approvals

Each tool has Codex's `approval_mode`: its own from `[mcp_servers.<name>.tools.<tool>]`, else `default_tools_approval_mode`, else `auto`. `Tool.NeedsApproval` decides: `approve` never asks, `prompt` always asks, `writes` asks unless the tool is annotated read-only, and `auto` asks unless the annotations say read-only, or both non-destructive and closed-world. The engine asks through the session's approval prompt, which PermissionRequest hooks can answer; headless runs and `approval_policy = "never"` refuse with a reason the model reads. `enabled_tools` and `disabled_tools` decide which tools exist at all.

The engine looks up and saves approvals by server and raw tool name. A role can approve only an unambiguous name. The engine considers enabled servers that are still starting when matching an approval. If a late server takes the same exposed name in a later catalog, it cannot inherit another tool’s approval.

The prompt for an MCP call offers "Yes, and don't ask again for this tool" beside yes and no, as Codex's MCP prompt offers "Allow and don't ask me again" (`codex-rs/core/src/mcp_tool_call.rs:1430`). The answer is `approval.ApproveTool`, and the engine calls `Manager.AlwaysAllow`: the tool's mode becomes `approve` in the manager at once, so the rest of the run and later runs stop asking, and `SetApproval` writes `[mcp_servers.<server>.tools.<tool>] approval_mode = "approve"` into the file `Options.ServerFile` names. `internal/app` names the file that configures the server, the trusted project file when it has the server and else the user file, as Codex does (`mcp_tool_call.rs:2345-2375`). When the file cannot be written, the session keeps the approval and the log says why.

From the command line, `uah mcp add <name> --approve` writes `default_tools_approval_mode = "approve"`, and `uah mcp approve <name> [tool] --mode <mode>` sets the default or one tool's mode through `SetApproval`; without `--mode` it prints them.
<!-- /memoria:section -->

<!-- memoria:section id="auth" files="auth.go login.go callback.go credentials.go server.go" -->
## Authorization

An HTTP server authorizes with a bearer token (`bearer_token_env_var` or an `Authorization` header) or with OAuth; a stdio server needs neither.

`Login` runs OAuth 2.1 through the SDK's `auth.AuthorizationCodeHandler`: it connects, and the server's 401 starts discovery (protected resource and authorization server metadata), client registration (`oauth.client_id`, else dynamic registration), PKCE, and the token exchange. This package adds the loopback callback on 127.0.0.1 (`/callback`, a port the OS picks unless `oauth.callback_port` or `mcp_oauth_callback_port` sets one), the printed URL, the browser, a 300 s wait, `scopes` and `oauth_resource`, and saving the tokens, including any refresh the SDK does at once.

A running server's `storedAuth` handler sends the stored token and lets the oauth2 package refresh it; each new token is saved back. A 401 never opens a browser: the server becomes `needs_login` with "Run `uah mcp login <name>`", which `/mcp`, `uah doctor`, and `uah mcp list` show. This is the same at startup, on a later call, and on a restart (which is how a 401 on the SDK's background SSE stream, which never asks the handler, ends): a call that gets a 401 fails with that message, and the server's later calls fail at once. `relogin`, from `RunCatalog`, `Tools` and `Status`, asynchronously reads a `needs_login` server's stored login again; when a usable one differs from the one it loaded (`loginChanged`), the server reconnects with a fresh handler, so a `uah mcp login` in another terminal takes effect at the next run, as Codex checks before each step. `Status` waits for the stored login check before reporting the result. If it changed, the first status report can show `starting` while the new connection proceeds in the background.

OAuth requests (discovery, registration, the token exchange, and refreshes) follow redirects only within the request's origin too (`oauthClient`), so a 307 or 308 cannot replay a code, refresh token, or client secret to another origin; Codex also refuses cross-origin OAuth discovery redirects. The SDK's other discovery checks, such as refusing private addresses, still apply.

Logins are stored as Codex stores them, under the server's name and a hash of its URL: in the OS keyring (service "uah MCP Credentials", through `github.com/zalando/go-keyring`), or in `~/.uah/mcp-credentials.json` (0600) when `mcp_oauth_credentials_store` is `file`, or `auto` (the default) and the keyring fails. `AuthStatusOf` reports "Bearer token", "OAuth", "Not logged in", or "Unsupported" without starting the server, with at most 5 s of discovery.
<!-- /memoria:section -->

<!-- memoria:section id="configuration" files="config.go configfile.go approve.go" -->
## Configuration and Codex

`ServerConfig` has Codex's keys and meanings, so a Codex `[mcp_servers]` section copies over; unsupported Codex keys are errors rather than ignored. The keys, defaults, and merge rules are in [the configuration reference](../../docs/configuration.md#6-mcp-servers). Differences from Codex: tool names are at most 64 characters (flat function names instead of namespaces), `auth` accepts only `oauth`, and client ID metadata documents are not offered. A server with another `auth` value (`ErrUnsupportedAuth`) is `failed` with the reason, and the other servers start; `uah mcp list` shows it with the reason, and `uah mcp login` refuses only it. Any other invalid value fails `NewManager`.

`AddServer` and `RemoveServer` edit a configuration file for `uah mcp add` and `remove` without rewriting it, with the editor in [internal/config/tomledit](../config/tomledit/tomledit.go) that the TUI's `/config` also uses: the go-toml parser finds the server's `[mcp_servers.<name>]` tables, those bytes are cut, and a new table is appended. Comments and the other keys stay as they were. The result must parse and validate before it replaces the file atomically with the same permissions; a server written as an inline table is refused. `SetApproval` sets one key the same way, with `tomledit.Set`.
<!-- /memoria:section -->

<!-- memoria:section id="extending" files="manager.go server.go" -->
## Extending

- **Another request to a server.** Use `Manager.request`, which waits for a restart, retries an unsent request, and marks a 401, and add the engine's side as another `op` of the MCP remote job plan.
- **A new transport.** `Manager.transport` returns the SDK transport for a configuration; add the case and its keys in `ServerConfig.validateTransport`.
- **Another credential store.** Implement `CredentialStore` and add a mode to `NewCredentialStore`.
- **Restarts.** `stopped` decides; `restart` and `restartDelay` hold the policy, and `await` is where calls wait.
<!-- /memoria:section -->
