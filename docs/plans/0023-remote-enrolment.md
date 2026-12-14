# 0023: Remote agent enrolment with one-time join tokens

- **PR:** #23 (branch `remote-enroll`)
- **Status:** in progress (review round 1 fixed, awaiting further review)
- **Area:** `internal/control` (tokens, server, client), `internal/app` (enrol, revoke, rotation), `internal/runtime` (remote, minimal), `internal/model`, `internal/cli`, `internal/tui`, `docs/remote-agents.md`, `docs/clock-in.md`

## Goal

Part 3 of Phase 3. An agent on a machine agentctl does not manage registers with an operator's `agentctl serve` over the TLS listener from #21, using a one-time join token, then clocks in and chats like a local agent. Nothing secret travels in the clear, the join token is useless after one use, and the operator can rotate or revoke the agent's access without touching the remote machine.

## Design

1. **Runtime `remote`** (`runtime.Remote`, `model.validateRuntime`). Like `none` (agentctl never starts or stops it) but it can hold a control token. `Start` and `Stop` return an error that points at `agent enroll` and `agent revoke`. `App.RefreshStatus` sets status `running` for a remote agent that holds a control token (it has joined), else keeps the stored `created` or `stopped`; the ACTIVITY column and silence audits then work from heartbeats unchanged (`working`, `idle`, `silent`). `CreateAgent` refuses `--runtime remote` when `control.listen` is empty, with a hint.
2. **Join tokens** live in `control-tokens.json` next to the control tokens, same lock (`control.lock`) and atomic write. Format version 2 -> 3: a new top-level `joins` map (agent id -> `{hash, expires}`), and per agent two flags, `pending` and `awaiting`. An older binary sees version 3 and refuses (`ErrNewerTokens`), never wipes. One join entry per agent, so a new `enroll` replaces (invalidates) the earlier one. 256 random bits, only the SHA-256 is stored. `Tokens.Join` consumes the entry and installs the new control token in one `Do` call, so two racing joins cannot both win. Expired, used, unknown and wrong-agent tokens give one error, `invalid or expired join token`.
3. **`agentctl agent enroll NAME [--ttl 15m] [--url tls://host:port]`** (`App.Enroll`): checks the agent is remote and a listener is configured, stores the join hash, audits `agent.enroll` (agent, ttl; never the token), prints `agentctl join tls://HOST:PORT --token JOIN --ca-sha256 FP` (JSON with `--json`). The URL is `--url`, else `tls://<first control.tls_hosts or the listen host or localhost>:<port>`; the fingerprint is the CA's (`ControlCAPEM`). The default TTL is 15m, at most 24h.
4. **Join exchange**: pre-auth request type `join` (`Request.Join`), served only on the TCP listener (the Unix socket answers `join is only served on the network listener`, since the operator machine needs no join). Failures are ordinary failed authentications, so they count in the #21 throttle. Success returns `Response.Token` (the new control token) and `Response.Agent` (the name). `Server.OnJoin` (set by serve) checks the agent exists and is remote, inside the token transaction; the audit entry `agent.join` (remote address, and `replaced an existing token` when the agent already had one) is written after commit, and if the audit write fails the new token is revoked again and the join fails closed (the join token is already consumed; enrol again).
5. **`agentctl join URL (token from env, file or stdin) (--ca-sha256 FP | --ca FILE) [--dir DIR]`** (`internal/cli/join.go`): needs no workspace. Dials with the explicit pin (new `control.DoPinned`), exchanges, writes `control-token` (0600), `control-ca.pem` and `agent.env` (AGENTCTL_CONTROL_URL, AGENTCTL_CONTROL_CA, AGENTCTL_AGENT_TOKEN_FILE) into DIR (default `<user config dir>/agentctl/agents/<name>`). Refuses to overwrite an existing token without `--force`. Prints the `set -a; . DIR/agent.env; set +a` line.
6. **Rotation for remote agents (superseded by security review round 1 below).** `RotateToken` for a remote agent only marks `pending` (serve cannot write the remote file). The next authenticated request that says it can store a token (`Request.CanRotate`, set by the client only when `AGENTCTL_AGENT_TOKEN_FILE` is set and holds the token it sent) gets the new token in `Response.Rotate`: serve rotates under the lock (old hash valid for the grace, counted from delivery), sets `awaiting`. The client writes it atomically (`WriteFileAtomic`, same writer as #18) after checking the file still holds the token it sent. The first request with the new token clears `awaiting`. A request with an old token while `awaiting` is set means the new token never got stored (crash, lost response): serve rotates again and re-delivers, so the agent recovers as long as an old token is still inside its grace. The client hook is in `control.Do`, so heartbeat, inbox, reply and the supervisor (which uses `control.Do`/`Send`) all get it with no edit to `internal/agentrun`.
7. **`agentctl agent revoke NAME`** (`App.RevokeAgent`): removes control token, old hashes and join token for any runtime, clears the heartbeat, sets a remote agent `stopped`, audits `agent.revoke`.
8. **TUI**: detail view shows runtime remote and its clock-in line (existing activity rendering); key `e` on a remote agent opens a modal with the enrol command.

## Items

- [x] 1. Plan committed (this file)
- [x] 2. `control`: token file v3 (joins, pending, awaiting), `Tx.SetJoin`, `Tokens.Join`, `VerifyEx`, `Deliver`
- [x] 3. `control`: server `join` request, `Rotate` delivery, throttle on failed joins, Unix socket refusal
- [x] 4. `control`: `DoPinned`, client-side rotation write in `Do`
- [x] 5. `runtime.Remote`, model validation, `RefreshStatus`, create refusal without listener
- [x] 6. `app`: Enroll, join hook and audit, RevokeAgent, RotateToken for remote
- [x] 7. CLI: `agent enroll`, `agent revoke`, `join`, start/stop messages, rotate-token message
- [x] 8. TUI modal and detail
- [x] 9. Tests (unit, TLS, integration with the real binary)
- [x] 10. Docs, `make codemap`, reference regeneration
- [x] 11. Verification and report

## Out of scope

Delivering cloud credentials to remote agents over the control channel (serve issuing credentials on request, so `agentctl creds` works remotely). Follow-up: it needs answers to: which roles may a remote agent request (all bound ones, or an allowlist per agent)? Credentials are short-lived but the channel must not log them; should an issue require a fresh heartbeat or an operator approval? Should a silent agent still get credentials? How is a stolen token's blast radius limited (per-request audit, rate limit, binding to the source address)? The audit entry per issue would also need a cap so a loop cannot fill the log.

## Review and fixes

Self-review while building (an external review has not happened yet; add its findings here).

1. **Lock order.** `StopAgent` takes the workspace lock and then `control.lock` (through `revokeControl`). If the join audit were written inside the token transaction it would take them the other way round and could deadlock with `agent stop`. Fix: the join transaction (`Tokens.Join`) only reads state (`JoinCheck`); the `agent.join` entry is written after it commits. `Enroll` and `RevokeAgent` use the existing order (workspace, then control).
2. **Audit failure after the token was issued.** Failure scenario: disk full, join succeeds, no `agent.join` entry exists, a control token is live. Fix: fail closed. `Server.join` removes the token again and answers `join failed: could not record it`; the join token is already spent, so the operator enrols again. Test: `audit failure undoes the join`.
3. **Crash between the rotation answer and the file write.** Failure scenario: serve rotated, the answer was lost or the agent died before `WriteFileAtomic`; the agent keeps its old token, which dies at the end of the grace period, and the new token exists only in a lost answer (serve stores only hashes). Fix: `awaiting` flag. While it is set, a request with an old token inside its grace makes serve rotate again and re-deliver, so the agent recovers any time before the grace ends. Test: `TestRotationCrashBeforeFileWriteRecovers`.
4. **Rotation sent to a client that cannot store it.** Failure scenario: a custom agent that reads only `AGENTCTL_AGENT_TOKEN` gets a rotation it throws away, then is locked out when the grace ends. Fix: serve hands a rotation out only when the request says `can_rotate`, which the client sets only when `AGENTCTL_AGENT_TOKEN_FILE` holds exactly the token it sent. A pending rotation just waits. Test: `TestRotationNotHandedToClientsThatCannotStoreIt`.
5. **Client overwrote a newer token.** Failure scenario: two requests in flight (heartbeat and long-poll recv of the supervisor) both receive rotations; the slower one would write an older token over a newer one. Fix: `storeRotated` writes only if the file still holds the token that was sent. The leftover case (file holds an old token inside its grace) recovers through finding 3. Known cost: a burst of concurrent requests during a rotation can produce one or two extra rotations; they stay inside the grace period and the `old` list is capped at 5.
6. **Server-supplied name used as a path.** Failure scenario: a hostile or buggy server answers a join with the name `../../.ssh` and `join` writes into the default folder. Fix: `model.ValidName` on the name before it becomes a folder.
7. **Join token spent, then the existing token file blocks the write.** Failure scenario: `agentctl join` without `--dir` finds the folder only after the exchange; refusing then loses the new control token. Fix: with `--dir` the check runs before connecting; without it the new token is kept as `control-token.new` and the error says so.
8. **Token file format.** Version 3 adds `joins`, `pending`, `awaiting`. A version 2 binary refuses the file (`ErrNewerTokens`) rather than starting over. `control_test.go` still covers refusing newer versions; `TestJoinTokenLifecycle` covers reading a version 2 file.
9. **State validation could brick the workspace.** `validateRuntime` runs when state is loaded, and I made it reject a remote agent with an image or command. `CreateAgent` did not check, so it could have saved a state that then failed to load. Fix: `CreateAgent` rejects those flags first. Test: `TestRemoteRuntimeValidation`.
10. **Test race (found by `-race`).** Running `serve` in-process while another goroutine calls `NewRoot` races on cobra's global flag variables; a TCP dial gives the detector no ordering. The test now waits for serve's stderr line (read under the buffer's lock).


### Security review round 1 (PR #23, `rv23/review.md`)

Design change for rotation (supersedes design item 6 and review items 3 to 5 above): T2 is minted once, when the rotation starts (`Tx.MarkRotate`). Its hash is `next` in the token record, with the grace deadline; its plaintext is in a 0600 file in `.agentctl/rotations/`. `PendingFor` hands the same T2 to the holder of the current token T1; `Promote` makes T2 current on its first use and drops every older hash. The `pending` and `awaiting` flags are gone.

R1. **Blocker: redelivery minted tokens.** Failure scenario: T1 leaks, the operator rotates, the agent gets T2 and T1 is valid for 10 minutes. The thief replays T1 with `can_rotate` set (a field anyone can set) and receives a freshly minted T3, which then never expires, so rotation extended the thief's access instead of ending it. Fix: no request ever mints; redelivery returns the same T2; T2's first use ends T1 with no further grace; if T2 is never used the rotation is abandoned after the grace period. Tests: `TestRotationStolenOldTokenMintsNothing` (thief and agent get the same T2, T1 dead after T2 is used, no old hashes, no open rotation), `TestRotationLostAnswerRedeliversTheSameToken`, `TestRotationSurvivesServeRestart`, `TestRotationConcurrentRequestsGetOneToken`, `TestRotationEndsWithGraceAndRevoke`, `TestRotationNeverMintsWithoutAMark`. Honest limit, now in the docs: rotation cannot evict a thief who holds the current token (first to use T2 wins); `revoke` and re-enrol do.
R2. **Blocker: join token in argv.** Failure scenario: `agentctl join --token T` shows T in `ps` and shell history on the remote machine for the whole 15 minutes. Fix: `join` reads `AGENTCTL_JOIN_TOKEN`, `--token-file` or `--token-stdin`; `--token` warns; `enroll` prints the environment form. Tests in `internal/cli/join_test.go`.
R3. **Tokens file wiped by a v4 file of another shape.** Failure scenario: a newer agentctl writes `{"version":4,"agents":[...]}`; the full parse fails with a type error, which was not `ErrNewerTokens`, so `Do` started over and revoked everything. Fix: `load` reads `version` on its own first and refuses (`ErrNewerTokens`) for a newer or unreadable one. Test: `TestTokensFileNeverWipedOnUnreadableVersion`. Non-JSON garbage still starts over (existing, tested behaviour).
R4. **Enrolling a live agent cut it off silently.** Fix: `enroll` refuses for an agent that has a control token unless `--force` (or `--yes`). Test in `enroll_test.go`.
R5. **Failed audit on join lost the previous token.** Failure scenario: disk full during `agent.join` for an agent that had a token: the old code deleted the entry, locking the agent out. Fix: `JoinUndo` restores the previous record (only if the new token is still current). Test: `audit failure undoes the join`.
R6. **`join` could lose the control token after spending the join token.** Fix: the token file is written first (temp file, rename); the CA and `agent.env` after, and a later failure names the saved token. A stale `control-token.new` is removed on the next successful write.
R7. **`storeRotated` accepted anything.** Fix: only over tls (pinned) or the local socket, and only 64 hex digits (`validTokenFormat`).
R8. **Pre-auth cost.** Fix: a join token that is not 64 hex digits is refused before the lock and any disk read (`TestMalformedJoinTokenTouchesNoDisk`); failures still count in the throttle.
R9. Nits: an existing `join` folder is tightened to 0700; `control-ca.pem` and `agent.env` are 0600; `ok: false` is explicit in the join refusal. Test added for exactly one winner among concurrent joins with one token (`TestJoinConcurrentSameTokenOneWinner`). Not done: `RecordJoin` still reopens the workspace on each join (rare, and it keeps serve from encrypting to a stale recipient list).

## Verification

Tests added:

- `internal/control/join_test.go`: join token lifecycle (issue, expiry, single use, re-enrol voids the earlier token, one constant error for empty, unknown, used, expired, misdirected tokens, only the hash stored, revoke drops it, expired joins pruned, version 2 file read); join over real TLS with a PEM pin and a fingerprint pin; wrong CA rejected (PEM and fingerprint) without spending the token; join refused on the Unix socket without spending the token; failed joins counted by the throttle (block, one summary line, a valid join still works from a blocked source); audit failure undoes the join; the audit gets the remote address and `replaced`; rotation delivered on the next request (heartbeat, recv, send), old token honoured during grace and dead after, crash before the file write recovers, no rotation for clients without a token file, `MarkRotate` needs an entry.
- `internal/app/enroll_test.go`: remote-runtime validation, start/stop messages, enrol (URL, command, fingerprint, audit has no token), join and `agent.join` audit incl. replaced, status running after join and stopped after revoke, rotation queued and audited, revoke for any runtime, refusals.
- `internal/model/runtime_validate_test.go`: remote cases.
- `internal/cli/join_test.go`: flag checks, files and modes (0600 token), refusal to overwrite and `--force`, fingerprint pin keeps the CA PEM, default folder by agent name and `control-token.new`, wrong CA and bad token leave the join token unspent.
- `internal/cli/remote_e2e_test.go`: the real binary end to end (init, serve --listen, create remote, enrol, join in a temp dir with no workspace env, heartbeat, `chat -m hi` answered with `agentctl reply` from the remote side, rotate and heartbeat again, revoke, heartbeat fails, audit entries and no join token in the audit).

Commands run: `gofmt -l .` (clean), `go vet ./...` with GOOS linux, windows and darwin, `go test -race ./...` (all packages pass), `make lint`, `make codemap-check`, `go run ./docs/gen docs/reference`.

Smoke by hand with the built binary (`bin/agentctl`, scratch workspace, serve killed by PID): init, `config set control.listen 127.0.0.1:17543`, `agent create rem --runtime remote`, serve, `agent enroll`, `join` from an `env -i` shell in another folder, heartbeat (list shows `running`, `working 0s ago`, runtime `remote`), `rotate-token` (queued message), heartbeat twice (token file changed, still works), a replayed join token (`invalid or expired join token`), `agent revoke`, heartbeat (`unauthorized`), and the audit log shows enroll, join, clockin, rotate (queued) and revoke.

Not verified: the TUI enrol modal and the `e` key (compiles, existing TUI tests pass, no new TUI test and not driven in a terminal); Windows and macOS runtime (vet only; the end-to-end test and `agent.env` need a POSIX shell and are skipped on Windows; the read-only-folder write failure case is skipped when running as root); a real second machine and a non-loopback network (everything ran over 127.0.0.1); `join` against a bring-your-own certificate (`control.tls_cert`).


Review round 1 re-verification: `gofmt -l .` clean; `go vet ./...` on linux, windows, darwin; `go test -race ./...` all pass; `make lint`; `make codemap-check`; reference regenerated. Hand smoke with the built binary: enrol prints the `AGENTCTL_JOIN_TOKEN=... agentctl join` form; join writes token, CA and env at 0600; heartbeat; `rotate-token` leaves one file in `.agentctl/rotations/`; the next heartbeat stores T2; the one after promotes it (rotations folder empty); T1 then gets `unauthorized`; `enroll` for an agent with a token is refused without `--force`; revoke, then heartbeat `unauthorized`. Still not run: Windows and macOS, a second machine, the TUI modal.

## Follow-ups

- Audit an entry when a rotation is delivered (`agent.token.rotate.delivered`), not only when it is queued.
- Cloud credentials for remote agents (above).
- Join over a configured source-address allowlist.
- `agentctl doctor` could report remote agents that joined but never clocked in.
- TUI: a test for the enrol modal.
