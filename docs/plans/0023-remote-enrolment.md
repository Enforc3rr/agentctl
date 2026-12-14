# 0023: Remote agent enrolment with one-time join tokens

- **PR:** #23 (branch `remote-enroll`)
- **Status:** in progress
- **Area:** `internal/control` (tokens, server, client), `internal/app` (enrol, revoke, rotation), `internal/runtime` (remote, minimal), `internal/model`, `internal/cli`, `internal/tui`, `docs/remote-agents.md`, `docs/clock-in.md`

## Goal

Part 3 of Phase 3. An agent on a machine agentctl does not manage registers with an operator's `agentctl serve` over the TLS listener from #21, using a one-time join token, then clocks in and chats like a local agent. Nothing secret travels in the clear, the join token is useless after one use, and the operator can rotate or revoke the agent's access without touching the remote machine.

## Design

1. **Runtime `remote`** (`runtime.Remote`, `model.validateRuntime`). Like `none` (agentctl never starts or stops it) but it can hold a control token. `Start` and `Stop` return an error that points at `agent enroll` and `agent revoke`. `App.RefreshStatus` sets status `running` for a remote agent that holds a control token (it has joined), else keeps the stored `created` or `stopped`; the ACTIVITY column and silence audits then work from heartbeats unchanged (`working`, `idle`, `silent`). `CreateAgent` refuses `--runtime remote` when `control.listen` is empty, with a hint.
2. **Join tokens** live in `control-tokens.json` next to the control tokens, same lock (`control.lock`) and atomic write. Format version 2 -> 3: a new top-level `joins` map (agent id -> `{hash, expires}`), and per agent two flags, `pending` and `awaiting`. An older binary sees version 3 and refuses (`ErrNewerTokens`), never wipes. One join entry per agent, so a new `enroll` replaces (invalidates) the earlier one. 256 random bits, only the SHA-256 is stored. `Tokens.Join` consumes the entry and installs the new control token in one `Do` call, so two racing joins cannot both win. Expired, used, unknown and wrong-agent tokens give one error, `invalid or expired join token`.
3. **`agentctl agent enroll NAME [--ttl 15m] [--url tls://host:port]`** (`App.Enroll`): checks the agent is remote and a listener is configured, stores the join hash, audits `agent.enroll` (agent, ttl; never the token), prints `agentctl join tls://HOST:PORT --token JOIN --ca-sha256 FP` (JSON with `--json`). The URL is `--url`, else `tls://<first control.tls_hosts or the listen host or localhost>:<port>`; the fingerprint is the CA's (`ControlCAPEM`). The default TTL is 15m, at most 24h.
4. **Join exchange**: pre-auth request type `join` (`Request.Join`), served only on the TCP listener (the Unix socket answers `join is only served on the network listener`, since the operator machine needs no join). Failures are ordinary failed authentications, so they count in the #21 throttle. Success returns `Response.Token` (the new control token) and `Response.Agent` (the name). `Server.OnJoin` (set by serve) checks the agent exists and is remote, inside the token transaction; the audit entry `agent.join` (remote address, and `replaced an existing token` when the agent already had one) is written after commit, and if the audit write fails the new token is revoked again and the join fails closed (the join token is already consumed; enrol again).
5. **`agentctl join URL --token T (--ca-sha256 FP | --ca FILE) [--dir DIR]`** (`internal/cli/join.go`): needs no workspace. Dials with the explicit pin (new `control.DoPinned`), exchanges, writes `control-token` (0600), `control-ca.pem` and `agent.env` (AGENTCTL_CONTROL_URL, AGENTCTL_CONTROL_CA, AGENTCTL_AGENT_TOKEN_FILE) into DIR (default `<user config dir>/agentctl/agents/<name>`). Refuses to overwrite an existing token without `--force`. Prints the `set -a; . DIR/agent.env; set +a` line.
6. **Rotation for remote agents.** `RotateToken` for a remote agent only marks `pending` (serve cannot write the remote file). The next authenticated request that says it can store a token (`Request.CanRotate`, set by the client only when `AGENTCTL_AGENT_TOKEN_FILE` is set and holds the token it sent) gets the new token in `Response.Rotate`: serve rotates under the lock (old hash valid for the grace, counted from delivery), sets `awaiting`. The client writes it atomically (`WriteFileAtomic`, same writer as #18) after checking the file still holds the token it sent. The first request with the new token clears `awaiting`. A request with an old token while `awaiting` is set means the new token never got stored (crash, lost response): serve rotates again and re-delivers, so the agent recovers as long as an old token is still inside its grace. The client hook is in `control.Do`, so heartbeat, inbox, reply and the supervisor (which uses `control.Do`/`Send`) all get it with no edit to `internal/agentrun`.
7. **`agentctl agent revoke NAME`** (`App.RevokeAgent`): removes control token, old hashes and join token for any runtime, clears the heartbeat, sets a remote agent `stopped`, audits `agent.revoke`.
8. **TUI**: detail view shows runtime remote and its clock-in line (existing activity rendering); key `e` on a remote agent opens a modal with the enrol command.

## Items

- [ ] 1. Plan committed (this file)
- [ ] 2. `control`: token file v3 (joins, pending, awaiting), `Tx.SetJoin`, `Tokens.Join`, `VerifyEx`, `Deliver`
- [ ] 3. `control`: server `join` request, `Rotate` delivery, throttle on failed joins, Unix socket refusal
- [ ] 4. `control`: `DoPinned`, client-side rotation write in `Do`
- [ ] 5. `runtime.Remote`, model validation, `RefreshStatus`, create refusal without listener
- [ ] 6. `app`: Enroll, join hook and audit, RevokeAgent, RotateToken for remote
- [ ] 7. CLI: `agent enroll`, `agent revoke`, `join`, start/stop messages, rotate-token message
- [ ] 8. TUI modal and detail
- [ ] 9. Tests (unit, TLS, integration with the real binary)
- [ ] 10. Docs, `make codemap`, reference regeneration
- [ ] 11. Verification and report

## Out of scope

Delivering cloud credentials to remote agents over the control channel (serve issuing credentials on request, so `agentctl creds` works remotely). Follow-up: it needs answers to: which roles may a remote agent request (all bound ones, or an allowlist per agent)? Credentials are short-lived but the channel must not log them; should an issue require a fresh heartbeat or an operator approval? Should a silent agent still get credentials? How is a stolen token's blast radius limited (per-request audit, rate limit, binding to the source address)? The audit entry per issue would also need a cap so a loop cannot fill the log.

## Review and fixes

(filled in as findings arrive)

## Verification

(filled in at the end)

## Follow-ups

- Audit an entry when a rotation is delivered (`agent.token.rotate.delivered`), not only when it is queued.
- Cloud credentials for remote agents (above).
- Join over a configured source-address allowlist.
