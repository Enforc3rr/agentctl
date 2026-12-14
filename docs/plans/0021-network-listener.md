# 0021: opt-in TLS network listener for `agentctl serve`

- **PR:** #21 (branch `tls-listener`)
- **Status:** merged (2026-12-14)
- **Area:** `internal/control` (tls, tlsclient, throttle, server, client), `internal/app/control.go`, `internal/runtime/runtime.go`, `internal/workspace/workspace.go`, `internal/cli/serve.go`, `internal/cli/doctor.go`, `internal/cli/misc.go`, `test/e2e.sh`, `docs/remote-agents.md`, `docs/clock-in.md`, `docs/chat.md`, `docs/team-and-security.md`, `docs/architecture.md`, `docs/roadmap.md`

## Goal

Phase 3 part 1. Until now `agentctl serve` listened only on a Unix socket, so only local agents could clock in and chat (0010, 0013, 0018, 0019). This adds an opt-in TLS listener so Docker agents (and, in #23, remote agents) can reach it. It is off by default; the Unix socket stays exactly as it is.

Phase 3 as a whole:

- **#21 (this plan):** the TLS listener, certificates, pinned-CA client, Docker agents get a token and chat.
- **#22:** managed agents (Claude Code, Codex, BYOK) running inside Docker.
- **#23:** remote agent enrolment with one-time join tokens, so a machine without access to the workspace folder can join.

## Design

1. **Opt-in.** `agentctl serve --listen ADDR` or `control.listen` (the flag wins). The setting is per machine, in `.agentctl/control.json` (see review item 4). No listener unless one is set. `control.tls_hosts` (list) and `--tls-host NAME` (repeatable) add certificate names. `agentctl config set control.listen :7443` and `control.tls_hosts` are accepted keys.
2. **TLS.** `tls.Config` with `MinVersion` and `MaxVersion` TLS 1.3. By default `serve` manages a private CA and a server certificate in `.agentctl/tls/` (`ca.pem`, `ca-key.pem`, `server.pem` = leaf + CA, `server-key.pem`), all ECDSA P-256, keys 0600, folder 0700, written atomically. The CA lives 10 years and is never renewed automatically (renewing it changes the pin on every remote machine); `doctor` warns when it is near expiry. The server certificate lives 90 days and is regenerated at 30 days left, when the SAN set changes (localhost, 127.0.0.1, ::1, host.docker.internal, plus configured hosts), when it no longer verifies against the CA, or when it cannot be parsed. A running `serve` re-checks on each handshake (cheap, cached), so renewal needs no restart. `--tls-cert/--tls-key` bring your own certificate (loaded at start, no renewal). `agentctl serve ca` prints the CA PEM on stdout and its SHA-256 fingerprint on stderr (`--fingerprint` prints only the fingerprint). The CA private key is never copied: only `ca.pem` goes to Docker agents.
3. **Client.** `tls://host:port` in `AGENTCTL_CONTROL_URL`. Trust comes only from `AGENTCTL_CONTROL_CA` (PEM file) and/or `AGENTCTL_CONTROL_CA_SHA256` (fingerprint of the CA certificate; hex, colons and a `sha256:` prefix accepted). System roots are never used. No pin is an error (`ErrNoPin`, which `heartbeat --every` treats as fatal rather than retrying). Verification is done by hand (`InsecureSkipVerify` with `VerifyPeerCertificate`, which is the only way to get a fingerprint-only pin): build a pool from the pinned certificate(s), take intermediates from the chain the server sent, and verify the leaf for the dialled host name or IP. With a fingerprint pin only, the trust anchor must be a certificate in the server's chain with that fingerprint; this is why the server sends the CA in `server.pem`. With both set, the anchor must come from the PEM and match the fingerprint. The token file is still read on every call, so rotation (0018) works.
4. **Auth surface.** The remote listener only serves `Handlers` (agent requests). A request whose type is an operator type (`chat.send`, `chat.history`) is refused with an error and the connection is closed, and counts as a failed auth. The per-agent tokens, pre-auth deadline, connection cap (shared with the socket), line limit and poll slots are the same code. Throttle (`authThrottle`, injected clock): 10 failed auths per remote IP within a minute blocks new connections from that IP for a minute (closed at accept, before the TLS handshake costs anything). Nothing is audited per attempt. When an IP becomes blocked, `serve` logs one summary line (`Server.Logf`); no token or request body is ever logged. The table is bounded (expired entries are pruned, hard cap).
5. **Docker agents.** When a listener is configured in `agentctl.yaml` (`control.listen`; the `--listen` flag alone is invisible to `agent start`, which is another process), `issueControlToken` issues a docker agent a token, writes `control-token` and `control-ca.pem` (the CA certificate only) into its credentials folder (0644 like other docker credential files, the agent folder above stays 0700), and sets `AGENTCTL_CONTROL_URL=tls://host.docker.internal:PORT`, `AGENTCTL_CONTROL_CA=/run/agentctl/control-ca.pem` and `AGENTCTL_AGENT_TOKEN_FILE=/run/agentctl/control-token`. The plain token is deliberately not put in the env for docker agents (`docker inspect` would show it, and the file is rotated). `runtime.Spec.HostGateway` makes the Docker runtime add `--add-host host.docker.internal:host-gateway` on Linux (Docker Desktop resolves the name itself). Rotation, stop and delete cover docker agents because they key on the token entry. Without a listener nothing changes for docker agents, and `agent start` prints one hint about `control.listen`. Known catch: on Linux the container reaches the host's docker bridge address, so the listener must bind that address or all interfaces (`:7443`), not `127.0.0.1`; `agent start` warns when `control.listen` is loopback-only.
6. **Doctor.** A `listener` check: not configured (info), or the address, SANs, expiry and CA fingerprint; warns within the renewal window or when the certificate is missing or expired.
7. **Windows and macOS.** TCP works everywhere. File-mode assertions are skipped on Windows. Tests that need Unix sockets use `os.MkdirTemp("", "ac")`.

Deviations from the brief, none of them weakening it:

- The plain `AGENTCTL_AGENT_TOKEN` is left out of a docker agent's env (the brief lists only the file); the file is what rotation updates.
- `serve --listen` alone is not seen by `agent start`, so Docker agents need `control.listen` in the config (documented; `agent start` prints the hint when it is missing).
- Besides bad tokens, an operator request over TCP and invalid JSON also count as failed auths for the throttle.
- At the connection cap the network listener closes at once instead of sending "server busy": a TLS client cannot read a plaintext line, and the handshake would otherwise block the accept path.
- `serve` now derives its signal context from `cmd.Context()`, so the integration test can stop it in process.

## Items

- [x] 0. This plan.
- [x] 1. `internal/control/tls.go`: CA and server certificate management (`TLSDir`, `EnsureCA`, `ServerCerts`, SAN diffing, renewal, fingerprint, `CertInfo`).
- [x] 2. `internal/control/tlsclient.go`, `client.go`: `ParseURL`, `Pin`, `PinFromEnv`, pinned verification, dial for `unix` and `tls`.
- [x] 3. `internal/control/throttle.go` and `server.go`: remote listener, operator refusal, throttle, `Logf`.
- [x] 4. Config: `control.listen`, `control.tls_hosts` in `internal/workspace`, `config set`.
- [x] 5. `internal/cli/serve.go`: `--listen`, `--tls-host`, `--tls-cert/--tls-key`, `serve ca`; heartbeat treats a missing pin as fatal.
- [x] 6. `internal/runtime/runtime.go`: `Spec.HostGateway`, testable run-args builder. `internal/app/control.go`: token, CA and env for docker agents, rotation, credential cleanup keeps `control-ca.pem`, the hint and the loopback warning.
- [x] 7. `agentctl doctor` listener check.
- [x] 8. Tests (see Verification).
- [x] 9. `test/e2e.sh` docker section.
- [x] 10. Docs: `docs/remote-agents.md`, `clock-in.md`, `chat.md`, `team-and-security.md`, `architecture.md`, `roadmap.md`, `AGENTS.md`, plans index, reference pages, `make codemap`.

## Out of scope

- Managed agents (Claude Code, Codex, BYOK) in Docker: #22.
- Remote machine enrolment with one-time join tokens, and any way to run operator commands (chat, TUI) over the network: #23 and later. The operator stays on the local socket by design.
- Mutual TLS, certificate revocation lists, automatic CA renewal.
- Passing a `--listen` flag value to `agent start` (it reads `.agentctl/control.json` only).

## Review and fixes

CI was green on the first push. The security review found three blockers and five should-fix items; each is below with its failure scenario and fix (second round of commits).

Blockers:

1. **Pre-auth DoS.** The 64-slot cap was shared by the socket and TCP, and handshake failures, pre-auth timeouts and hang-ups before auth were never throttled. Any host that could reach the port could open about 32 connections a second, each holding a slot for the 2 second pre-auth deadline, and lock out every local agent and `agentctl chat` for as long as it liked. Fix: the network listener has its own cap (`maxRemoteConns` = 32); one source may hold at most 8 unauthenticated connections (`maxPreAuthPerIP`; 2 once blocked); a failed handshake, a pre-auth timeout, an oversized request and a hang-up before auth all count as failures (`Server.handle`). Tests: `TestPerIPPreAuthConnectionLimit`, `TestRemoteCapDoesNotStarveSocket`, `TestPreAuthFailuresAreThrottled`, `TestPreAuthLimits`.
2. **Throttle bypass.** Once the table held 4096 live entries, `fail()` ignored new sources, so an attacker with a whole IPv6 /64 (2^64 addresses) was never blocked; and each address was its own key. The old test "table bounded" enshrined this. Fix: keys are IPv4 addresses (IPv4-mapped IPv6 normalised) or IPv6 /64s (`throttleKey`); a full table evicts the least recently active idle entry (then the block ending soonest) so new sources are always tracked; pruning runs on a 30 second timer, not on the accept path. The old test was replaced by `TestThrottleKeys` and `TestThrottleEvictionAndPrune`.
3. **Shared-IP lockout.** On Docker Desktop and behind any NAT all containers share one source address, so ten bad requests from one compromised container blocked every agent and the host's own heartbeats, repeatedly. Fix (design choice): the throttle never refuses a connection that authenticates. A blocked source still gets the TLS handshake and one short (1 second) single-request connection, at most 2 at a time; a valid token on it works normally, a bad one is closed and not counted again. Only unauthenticated attempts are limited. Cost: a blocked source can still make the server do a handshake per attempt, bounded by the 2 slot cap. Test: `TestThrottleOverTLS` (valid token works from a blocked IP). Documented in `docs/remote-agents.md`.

Should fix:

4. **A pulled config could open a port.** `control.listen` lived in the committed `agentctl.yaml`. Fix: `control.*` keys are stored per machine in `.agentctl/control.json` (`Workspace.LiveControl`, `UpdateControl`; `config set control.*` writes there). A `control` section in `agentctl.yaml` is ignored with a warning from `serve`, `agent start` and `doctor` (`IgnoredControl`). `serve --listen` still works and wins. `serve` prints a warning for `:PORT`, 0.0.0.0 and `::`, and `doctor` warns too. The firewall docs now say to use `docker network inspect`, or allow the `docker0` and `br-*` interfaces, instead of one range. Tests: `TestControlYAMLIgnored`, the doctor test.
5. **BYO certificate with Docker agents.** Docker agents always got the generated CA, so a BYO certificate could not be verified by them. Fix: `--tls-ca` (or `control.tls_ca`) is required with `--tls-cert/--tls-key`; `StaticCertificate` checks that the CA signed the certificate; Docker agents get that CA (`App.ControlCAPEM`); `serve ca [--tls-ca]` prints it; `agent start` refuses a BYO certificate with no CA. Tests: `TestStaticCertificateNeedsCA`, `TestDockerAgentGetsBYOCA`, `TestServeBYOCertNeedsCA`.
6. **Leaf fingerprint pins.** A fingerprint pin only considered the certificates after the leaf, so a BYO self-signed certificate could not be pinned. Fix: a fingerprint may name the CA or the leaf; candidates are all certificates in the chain with that SHA-256, and a pinned leaf is verified as its own root, which still checks its validity period and the host name. Tests (`TestPinVerify`, `TestLeafFingerprintHandshake`) cover CA and leaf pins, wrong host, expired and not yet valid, and a forged leaf from another CA with the real CA (or the real leaf) appended, for PEM, CA-fingerprint and leaf-fingerprint pins.
7. **Certificate renewal and the lock.** The store's lock waits (`LocalLock` blocks), so contention already could not fail a handshake, but a failing renewal could. Fix: `Certificate()` keeps serving the cached certificate while it is still valid if renewal fails, and retries a minute later. `TestConcurrentRenewalHandshakes` runs 8 clients handshaking while other stores rewrite the files and the renewal point passes; `TestCertificateKeepsServingWhenLockFails` covers the fallback.
8. **Windows CA key.** Documented: modes are not enforced, no ACLs are set; protect the folder through the user profile.

Nits: the server certificate is now written before its key (a reader of the pair always holds the store lock, and a crash in between is detected and regenerated). The docker token file stays 0644, with a comment: the container can run as another uid, and the 0700 agent folder keeps other host users out. The forged-leaf fingerprint test is in `TestPinVerify`.

Known limit from the first round: in the sandbox this was built in, containers cannot reach any host port, so the Docker-to-host leg could not be exercised there. The e2e section probes with `nc` first and skips in that case; CI ran it in full and passed.

## Verification

Tests added:

- `internal/control/tls_test.go`: certificate creation (SANs, 90-day life, key and folder modes on Unix), reuse, SAN change (CA untouched), renewal at under 30 days with an injected clock, renewal inside a running store, refusal to replace a CA that lost its key; handshake with a pinned PEM, a fingerprint (colons, upper case, `sha256:` prefix) and both; chat `send` and `recv` over TLS; wrong CA PEM, wrong fingerprint, no pin (`ErrNoPin`), malformed fingerprint and a name not in the certificate are all refused; TLS 1.2 refused; operator requests refused over TCP (and the agent token refused as operator on the socket); the throttle with an injected clock (block at the 10th failure, release after a minute, slow failures never block, table bounded); the throttle end to end over TLS with one summary line and the socket unaffected; URL parsing.
- `internal/runtime/docker_args_test.go`: `docker run` args and env-file (`--add-host` only on Linux with `HostGateway`, token never in args, newline refused).
- `internal/app/tls_docker_test.go`: with a fake docker CLI script, a docker agent without a listener is unchanged and gets one hint; with `control.listen` it gets the token file (0644), `control-ca.pem` (certificate only), the three env vars, no plain token, `--add-host` on Linux; refresh keeps both files; rotation works and honours the grace; stop revokes.
- `internal/cli/serve_tls_test.go`: `serve --listen 127.0.0.1:0 --tls-host` in process, then the real `heartbeat` (PEM and fingerprint pins, wrong pin, no pin, `--every` ends on no pin), token-file rotation, `reply`, `reply --stream` and `inbox` over `tls://`, operator `chat.send` on the socket; `serve ca`; `config set control.*`; `doctor` listener check on and off.
- `internal/agentrun/tls_test.go`: the supervisor takes a chat turn and clocks in over `tls://`.

Commands run: `gofmt -l .` (empty), `go vet ./...` with GOOS linux, windows and darwin, `go test -race ./...`, `make codemap-check`, `make lint`, `make e2e` (sections 1 to 9 pass; section 10 reached the heartbeat and failed only because containers cannot reach the host in this sandbox, then the probe above was added).

Smoke with the real binary (temp workspace, `serve --listen 127.0.0.1:PORT`, killed by PID): a local agent running `agentctl heartbeat` and `inbox`/`reply` over `tls://` with the CA pin showed `working` in `agent list`, and `agentctl chat bot -m ... --wait` got its reply. A real Docker agent (alpine, `control.listen :PORT`) started with the right env, `--add-host host.docker.internal:host-gateway` and the files in its credentials mount; heartbeat, reply and heartbeat after `agent rotate-token` worked from an alpine container using the same mount and env but `--network host` (the bridge route is blocked here); stop removed the credentials folder.

Second round (review fixes): new tests listed under each review item above; commands re-run are listed in the final commit message of the round and below.

Not verified: the container-to-host route over the Docker bridge (see above), Windows and macOS (CI), and `serve` renewal on a real 60-day clock beyond the unit test.

## Follow-ups

- #22 and #23 as above.
- Operator token rotation without restarting `serve` (still open from 0018).
