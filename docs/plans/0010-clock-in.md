# 0010: clock-in (agentctl serve, per-agent tokens, heartbeats)

- **PR:** #10 (branch `clock-in`)
- **Status:** merged (562d7b2, 2026-12-12)
- **Area:** `internal/control`, `internal/app/control.go`, `internal/cli/serve.go`, `internal/app/app.go`, `internal/tui`, `docs/clock-in.md`

## Goal

Phase 1 knew whether an agent's process was up, not whether it was doing anything. Phase 2 part 1 lets an agent report that it is alive and what it is doing, so `agent list` can show "working 2m ago" or "silent 15m". The same control server was meant to carry chat later (0013).

## Design

- **Control server.** `agentctl serve` listens on a Unix socket, `.agentctl/control.sock`, mode 0600. Protocol is newline-delimited JSON, one request and one response, dispatched by a `type` field through a handler map (`internal/control/server.go`, `NewServer`, `Listen`, `Serve`). Limits: 64 KiB per line, 64 concurrent connections, deadlines per request, graceful shutdown. Socket paths over 100 bytes are refused with a clear error (`CheckSocketPath`).
- **Per-agent token.** 32 random bytes from `crypto/rand`, made on `agent start` for local agents, written to `credentials/control-token` (0600) and passed as `AGENTCTL_AGENT_TOKEN` plus `AGENTCTL_CONTROL_URL`. Only the SHA-256 is stored, per machine, in `.agentctl/control-tokens.json` (`internal/control/token.go`, `Tokens`), never in shared state or the audit log. Compared in constant time. The agent id always comes from the token, so an agent cannot name another agent.
- **Heartbeats.** `agentctl heartbeat [--state idle|working|blocked] [--task TEXT] [--every 30s]` (`internal/cli/serve.go`). Stored per machine in `.agentctl/heartbeats.json` (`internal/control/store.go`, `Store`), because they change too often for the encrypted shared state. The task is cut to 200 characters (`maxTask`) and control characters are stripped (`CleanTask`).
- **Activity.** `app.Activity` (`internal/app/control.go`) feeds an ACTIVITY column in `agent list`, `agent show`, `--json` (an `activity` object or `null`) and the TUI. "silent" means no heartbeat for 3 times `clock_in.interval` (default 30s); `-` when the agent is not running.
- **Audit.** The first heartbeat of a run writes `agent.clockin` via `App.RecordFirstClockIn`, through `ws.Update`, which holds the cross-process lock so `serve` can write state.
- **Docker agents get no control variables yet**: a container cannot reach a host Unix socket reliably, and TCP needs TLS (documented in `docs/clock-in.md`).

## Items

- [x] 1. `internal/control/server.go`: listener, handler map by `type`, line reader with the 64 KiB cap, deadlines, connection cap, shutdown.
- [x] 2. `internal/control/token.go`: `NewToken`, `HashToken`, `Tokens` (set, remove, verify) with a file lock, `TokenFile = "control-token"`, `AgentToken()` reader for the client side.
- [x] 3. `internal/control/store.go`: heartbeat `Store` (atomic writes), `CleanTask`, `Activity` computation.
- [x] 4. `internal/control/client.go`: `Do`, with `ErrRejected` for `ok:false` answers.
- [x] 5. `internal/cli/serve.go`: `serve` and `heartbeat` commands, including the `--every` loop.
- [x] 6. `internal/app/app.go` and `control.go`: `issueControlToken` on `agent start`, revoke on stop and delete (`revokeControl`), `WriteCredentials` allows the `control-token` file.
- [x] 7. `App.Activity` and the ACTIVITY column in `agent list` / `agent show` / `--json`; TUI list and detail, refreshed on its 3 s tick.
- [x] 8. `RecordFirstClockIn` and the `agent.clockin` audit entry.
- [x] 9. Docs: new `docs/clock-in.md`; `docs/cli.md`, `docs/tui.md`, `docs/roadmap.md`, README, regenerated `docs/reference/`.
- [x] 10. Review fixes (below), each with a test in `internal/control/control_test.go` or `internal/app/control_test.go`.

## Out of scope

- Docker and remote agents, TCP with TLS (still open; Phase 3).
- Token rotation on `refresh` and a went-silent audit event (done in 0018).
- Chat (0013).

## Review and fixes

The review found two blockers, nine should-fix items and several nits. Fixed in `52507ee` (PR branch commit).

Blockers:

1. `serve` is long-running and `Workspace.Open` reads `agentctl.yaml` once. The first clock-in's `Update` then saved state encrypted to the recipients cached at startup. A `team add` or a `git pull` while `serve` ran would lock a new teammate out, or re-grant state to a removed one, and the stale recipients hash hid the tripwire. Fix: `serve` re-opens the workspace before each audit write (fresh recipients, tripwire runs). Test adds a teammate after `serve` starts.
2. `agent start` on an already-running agent replaced the token hash and file before `rt.Start` failed with "already running"; the running process kept an env token that no longer verified and `heartbeat --every` exited. Fix: issue the token only after the already-running check and revoke it if the start fails.

Should-fix:

3. A `null` or garbage JSON file made the store map nil and panicked in a connection goroutine, killing the daemon. Fix: such files count as empty, and handlers and the first-clock-in goroutine recover from panics.
4. Stale heartbeats survived stop, crash, restart and delete, showing "working 30s ago" for a dead run. Fix: the entry is cleared on start, stop and delete, and entries of deleted agents are pruned.
5. The first-clock-in audit could be lost forever when `Update` failed. Fix: retried on the next heartbeat until it succeeds; the entry includes the host name.
6. Stale-socket handling treated any dial error as stale, so a saturated live server could have its socket unlinked, and two racing `serve` starts could both bind. Fix: `serve.lock` held for the process life, only `ECONNREFUSED` and `ENOENT` count as stale, `Lstat` checks the path is a socket, and only our own socket is removed on shutdown.
7. A client without a token could hold all 64 slots by waiting out the 10 s deadline. Fix: 2 s deadline before the first valid request, `server busy` answer at the cap.
8. Any `ok:false` answer ended `heartbeat --every`, and a wrapper started before `serve` exited. Fix: only `unauthorized` is fatal; the first send is retried too.
9. A module could return a file named `control-token` and overwrite the token. Fix: the name is reserved.
10. Revocation errors on stop and delete were ignored. Fix: reported.
11. Docs overclaimed ("an agent cannot clock in as another", "never stops the server", 0600 on Windows). Fix: corrected to say same-user processes can read other agents' token files, and that on Windows access rests on the folder ACL.
12. Nits done: accept errors such as `EMFILE` are retried instead of ending `serve`; the conn set is checked after registering at shutdown.

Nits left as they were: `CleanTask` strips only control characters, so bidi overrides and zero-width characters can still appear in a heartbeat task (chat text got a stronger filter in 0013); `Verify` re-reads the token file on every request.

CI: no failing run is recorded on this branch. The Windows and Linux failures of `TestPreAuthDeadlineAndBusy` that this code later showed are in 0012.

## Verification

- gofmt, vet for linux, windows and darwin, `go test -race ./...`.
- Smoke on Linux: a local agent looping `agentctl heartbeat --state working --task "indexing repo"` showed `working 2s ago` in `agent list`; the socket was `srw-------`; a wrong token got `unauthorized` and exit 1; the socket was removed when `serve` stopped.
- Not verified: behaviour on Windows beyond CI; Docker agents (not supported).

## Follow-ups

- Docker and remote agents over TCP with TLS (Phase 3, backlog, listed in `docs/clock-in.md`).
- `CleanTask` in `internal/control/store.go` still strips only `unicode.IsControl` runes; a heartbeat task can carry bidi overrides or zero-width characters and spoof its table row.
- An agent that crashes before its first heartbeat is never reported (documented in `docs/clock-in.md`).
