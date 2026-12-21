# 198 · MCP access after login

## Summary

An open uah session can use a new OAuth login. Run `uah mcp login <name>` in another terminal with the same store, server name and URL. In the active run, ask for a fresh call to a tool that was already available. If the tool was absent at the start, name it in a new prompt. Use Enter when idle or Tab to queue it while busy. `/mcp` checks the login and shows a snapshot. It may show `starting` until the connection finishes.

## What must be done

Review `ledger/198-mcp-reauth` for the next release. Keep the existing per-run tool set, approval policy and no-replay rule. The change belongs to `viktordanov/uah`. It needs no uah-core release, data migration, background polling or new configuration.

## What failed and what changed

Baseline `1eaf333b` in `viktordanov/uah`. The local fix starts at `1eafb7cd`. References below use the tested revision `1eaf0c5b` unless marked otherwise.

- **An offered tool lost access.** At baseline `internal/mcp/call.go:125–154` a new call returned the previous login error until a status or catalog request intervened. On the fixed branch, a request to a server in `needs_login` starts or joins one store check within its own timeout. The old action stays failed. In the same interactive run, a declined call still failed and the next approved call returned `authorized` (`internal/mcp/call.go:65–111,129–162`, `internal/mcp/server.go:294–325`, `internal/engine/embedded/mcplogin_test.go:53`).
- **The server forgot the HTTP session.** A 404 followed by a login challenge on initialization left the server restarting. A late restart could replace the connection, and repeated renewals exhausted the crash budget in the regression fixture. Only an explicit session rejection permits another send. A login challenge ends the call. A superseded restart cannot install a result (`internal/mcp/server.go:166–213,239–274`, `internal/mcp/reauth_test.go:59,105`).
- **Token refresh and expiry.** The original handler compared with its initial token pair. Its own rotation looked like another login. A token expiring without refresh failed locally before HTTP. A late refresh could overwrite an already saved login. Compare with the last loaded or saved login, recognize renewed expiry, report local expiry as needing login and check the store before writing a refresh (`internal/mcp/auth.go:169–195,305–358`, `internal/mcp/reauth_internal_test.go:19,53,86`).
- **Three timing issues surfaced in two reviews.** A stalled token endpoint blocked login checks. A late rejection of the old token could invalidate the new one. A save that extended the same token could look like a new login. `1eaf4b62` separates network refresh from stored-login checks and tracks which token was rejected. `1eaf0c5b` keeps the local save and its in-memory update together. Each regression failed before its fix. The focused suite passed 20 times under the race detector (`internal/mcp/auth.go:172–192,272–358`, `internal/mcp/reauth_internal_test.go:124,206`).
- **First login already worked.** The login command and the session use separate store handles (`internal/app/mcp.go:19–41`, `internal/mcp/login.go:152–166`). The interactive test observed the ready server through `/mcp`. An unavailable tool stayed absent during the run, then succeeded in the next run of the same session (`internal/engine/embedded/mcplogin_test.go:80`). A live steer keeps the current tools. Naming a server gives it its startup wait. Unnamed optional servers share 250 ms (`internal/tui/state/sendkeys.go:36–54`, `internal/session/dispatch.go:88–105`, `internal/mcp/catalog.go:11–16,34–94`, `internal/mcp/status.go:62–72`).

## Reproduce

From the implementation worktree, use the loopback OAuth server, temporary file stores, fake model and synthetic approvals built into these tests.

```sh
rtk proxy env SHELL=/bin/bash GOWORK=off GOPROXY=off go test -race -count=1 \
  ./internal/mcp ./internal/engine/embedded ./internal/tui/render \
  -run '^Test(LoginCheckDuringSave|LoginRejectionDuringRefresh|Embedded_MCP(Reauth|FirstLogin)DuringRun|LoginBeforeRejection|RevokedRefreshNeedsLogin|LoginRequiredDuringSessionRenewal|RepeatedSessionRenewal|OwnRefreshIsNotANewLogin|LoginExpiresWithoutRefreshToken|RequestsShareLoginCheck|LostReplyNeverReplaysAndRetiresSession|Screen_MCP)$'
```

The same-run and renewal tests failed before the fix. Both now pass, along with cancellation, close, unchanged-login, revoked-refresh and stable-catalog checks. A working connection keeps its identity until rejected. If a replacement login was saved first, the first rejection still ends the action and the following call can use the replacement (`internal/mcp/reauth_test.go:19`).

No live provider, OS keyring or real session was used for these tests. The credential-store interface offers separate load and save operations. Checking for a changed login before saving reduces stale writes but cannot serialize simultaneous writers in different processes (`internal/mcp/credentials.go:64–69`).
