# 0018: rotate agent control tokens and audit agents going silent

- **PR:** #18 (branch `rotate-silent`)
- **Status:** merged (27f02d0, 2026-12-14)
- **Area:** `internal/control/token.go`, `internal/control/silence.go`, `internal/app/control.go`, `internal/app/app.go`, `internal/cli/agents.go`, `internal/cli/misc.go`, `internal/cli/serve.go`, `docs/clock-in.md`, `docs/chat.md`

## Goal

Two follow-ups to clock-in (0010) that the maintainer asked for after v0.1.0: control tokens that live forever are a weak credential, and a silent agent showed only in the ACTIVITY column, with no audit trail. This adds rotation (on `refresh` and on demand) and `agent.silent` / `agent.back` audit entries written by `serve`.

## Design

- **Rotation.** `agentctl refresh` rotates the control token of each running agent by default (`--no-rotate` skips it). `agentctl agent rotate-token NAME [--grace 10m]` does one agent. The old token stays valid for a grace period: `clock_in.token_grace` in `agentctl.yaml` (default `control.DefaultGrace`, 10 minutes), stored with the hash and pruned by `serve` (`Tokens.Prune`). At most 5 old entries are kept (`maxOld`).
- **Agents pick up the new token without a restart.** They read `AGENTCTL_AGENT_TOKEN_FILE` (else `$AGENTCTL_CREDENTIALS_DIR/control-token`) on every request and use `AGENTCTL_AGENT_TOKEN` only when no file exists (`control.AgentToken`). The Python and Go chat examples and the `heartbeat`, `inbox` and `reply` commands were changed to do this. An agent that reads only the env var stops working after the grace period; the `refresh` output says so.
- **One lock.** Rotation, start, stop and revoke all take `control.lock`. Rotation checks inside the lock that the agent is running, writes the token file (fsync, rename, a few retries on Windows), then updates the hash. `Tokens.Rotate` fails when there is no entry, so rotation never creates a token. Audited as `agent.token.rotate` (never the token).
- **Versioned token store.** `control-tokens.json` carries a version (`tokensVersion = 2`); a newer file is refused rather than wiped by an older build.
- **Silence audit.** `serve` calls `App.CheckSilence` every `clock_in.interval` (re-read each tick). A running agent that has clocked in and is silent for 3 intervals gets one `agent.silent` entry (actor `agentctl serve`) per episode, and `agent.back` with the duration when it reports again. Silence is counted from the later of the last heartbeat and the serve start, so a `serve` outage does not look like silence. Episode state is in `.agentctl/silence.json` (`SilenceStore`, `DetectSilence`) and survives a `serve` restart; the workspace is re-opened before each audit write.

## Items

- [x] 1. `internal/control/token.go`: `Tx.Rotate`, per-entry expiry, `Prune`, `Do` transaction helper, `maxOld`, `tokensVersion`, `TokenFileEnv`, `AgentToken` reading the file first.
- [x] 2. `internal/app/control.go`: `RotateToken`, `RotateAgentToken`, `auditRotations`; start, stop and revoke under `control.lock`.
- [x] 3. `internal/app/app.go`: `refresh` rotates running agents (`RefreshRunning`).
- [x] 4. `internal/cli/agents.go`: `agent rotate-token NAME [--grace]`; `internal/cli/misc.go`: `refresh --no-rotate` and its output text.
- [x] 5. `internal/workspace/workspace.go`: `clock_in.token_grace` (`GraceDuration`, `LiveClockIn`).
- [x] 6. `internal/control/silence.go`, `internal/app/control.go` `CheckSilence`, `settlePending`; `internal/cli/serve.go` runs it on a ticker.
- [x] 7. Clients: `internal/cli/chat.go` and `serve.go` read the token file per call; `examples/chat/python/agent.py` and `examples/chat/go/main.go` updated.
- [x] 8. Tests: `internal/app/rotate_test.go` (including concurrency under `-race`), `internal/control/control_test.go`, `internal/cli/clockin_test.go`.
- [x] 9. Docs: `docs/clock-in.md`, `docs/chat.md`, `docs/cli.md`, reference pages for `agent rotate-token` and `refresh`.
- [x] 10. Review fixes and the Windows CI fix (below).

## Out of scope

- Operator token rotation without restarting `serve` (still open).
- Docker and remote agents (Phase 3).

## Review and fixes

One blocker, six should-fix items, nits and test critiques. The review was by reading only. Fixed in `427b41b` (PR branch commit).

Blocker:

1. Rotation was not atomic with stop, start or another rotation: the hash update and the file write were separate steps and the lock covered only the first. A stop between them made `Rotate` create an entry for a stopped agent (a valid token for a dead agent); a start between them left the file holding token A while the store held B, so the agent got `unauthorized` on every request; two rotations at once could leave the file with the older token, which then expired at the end of its grace. Fix: one `control.lock` across the running check, file write and hash update, shared with start, stop and revoke, and `Rotate` never creates an entry.

Should-fix:

2. `refresh` rotating every agent would give 401 ten minutes later to any agent that reads only `AGENTCTL_AGENT_TOKEN`. The reviewer asked for opt-in. Fix chosen: rotation stays the default, with `--no-rotate`, and docs and the `refresh` output tell custom agents to read the token file. (This was a decision to keep the default, not an adoption of the suggestion.)
3. After a `serve` outage longer than 3 intervals the first check logged `agent.silent` for every agent, then `agent.back` on the next heartbeat. Fix: silence is measured from the later of the last heartbeat and the serve start.
4. The audit entry and the episode file could disagree (a kill between `ws.Update` and `Save` logged `silent` twice; a failing `Save` repeated it each tick). Fix: pending and settled episodes (`settlePending`) avoid duplicate entries.
5. Windows: `os.Rename` onto `control-token` fails with access denied while an agent has the file open, after the hash had already rotated. Fix: the file is written first and the rename is retried; if it cannot be written the hash is unchanged.
6. `app.writeAtomic` did not fsync, so the token file could be empty after a power loss. Fix: fsync before rename.
7. `CheckSilence` and its ticker used the interval from startup config. Fix: re-read each tick.
8. Nits fixed: `Old` is capped at 5 entries; a newer-format token store is refused, not wiped.

Tests the reviewer called weak were strengthened: concurrent rotate, stop and start cases under `-race`.

CI failure:

9. Windows, on `04b20cb` (PR branch commit): `TestAgentListActivity` (an unexpected list output) and `TestHandlersMapAndConcurrency` (client `i/o timeout` on the socket) failed. CI was green on the next commit, `427b41b` (PR branch commit), which contained the fixes above. The commit message does not say which change fixed these two tests, so I cannot name the cause.

## Verification

- `go test -race` including the new concurrency tests; Windows and macOS through CI.
- Not verified: the Windows rename retry against a real agent holding the file open (tests skip Windows for that path); behaviour with third-party agents that read only the env var.

## Follow-ups

- If saving the new hash fails after the token file was written, the agent holds a token the store does not know. It is audited but there is no rollback (known residual).
- An agent that crashes before its first heartbeat is never reported as silent (documented in `docs/clock-in.md`).
- Operator token rotation without restarting `serve` (roadmap item).
