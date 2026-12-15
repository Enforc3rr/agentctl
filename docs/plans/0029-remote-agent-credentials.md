# 0029: Deliver cloud credentials to remote agents over the control channel

- **PR:** #29 (branch `remote-creds`)
- **Status:** merged (2026-12-15)
- **Area:** `internal/control` (request `creds`, client, writer, refresh loop), `internal/app` (issuing, rate limit, audit), `internal/cli` (`agentctl creds` on a joined machine), `internal/fakes` (STS fake), `docs/remote-agents.md`

## Goal

A remote agent (runtime `remote`, enrolled with `agent enroll` and `agentctl join`, plan 0023) clocks in over the TLS listener (plan 0021) but gets no cloud credentials. Local and Docker agents read short-lived credential files that agentctl writes into the agent's credentials folder. This PR gives a remote agent the same credentials, refreshed before they expire, over its own authenticated control connection, so nobody copies files by hand and no long-lived secret ever leaves the operator machine.

## Threat model

Assets: the operator's own cloud credentials and keys (the AWS admin role chain, the GCP admin token, the GitHub App key, the kubeconfig); the agent's role credentials (short-lived); the agent's control token.

| # | Attacker | What they can do | Defence |
|---|---|---|---|
| T1 | Someone who steals an agent's control token (disk, backup, process list of the remote machine) | Ask `serve` for that agent's credentials until the token dies | Blast radius is that agent's own bindings and nothing else. Every issuance is audited (agent, modules, roles, expiry, source address). Issuance is rate limited per agent. `agent revoke` kills the token at once. Credentials already issued die at their TTL. Rotation replaces the token (plan 0018/0023 limits apply: it cannot evict a thief who already holds the current token; revoke can). While a rotation is open, or inside a rotated-out token's grace window, `creds` is refused with `unauthorized: token rotated, use the new token` (review round 1, item R3). |
| T2 | Network attacker | Read or alter the exchange | TLS 1.3 with the pinned CA (plan 0021). Credentials only ever travel inside that channel, never over a Unix socket path that is not the local one, never in argv, never in logs. |
| T3 | A compromised or malicious agent asks for other agents' credentials, or the operator's | Privilege escalation | The agent is identified only by its token, never by a name in the request. `serve` issues for the agent id the token maps to, from that agent's bindings in the state. There is no agent field in the request. The operator's own credentials are only the input to minting (AssumeRole, impersonation, installation token, TokenRequest); they are never in a response. A test greps the answer for the operator's secrets. |
| T4 | A stolen token used in a loop | Fill the audit log, hammer the cloud APIs, exhaust `serve` | Per-agent sliding-window limit (10 issuances per 10 minutes), one issuance at a time per agent, and the refusal itself is audited once per window, so the log grows by at most about 11 entries per agent per 10 minutes. |
| T5 | A hostile or compromised `serve` (or a pinned-CA mix-up) answers with a crafted payload | Code execution on the remote machine through the files or environment it is told to write | The client only writes plain file names (no separators, no reserved names), caps total size, expands only `${AGENTCTL_CREDENTIALS_DIR}`, and refuses environment names that change what a program loads or runs (`LD_*`, `DYLD_*`, `PATH`, `BASH_ENV`, `NODE_OPTIONS`, ...). Defence in depth: the server is the operator and is trusted by the pin. |
| T6 | Another user on the remote machine | Read credentials from disk | Folder 0700, files 0600, atomic replace, a manifest so only files we wrote are ever removed. Removal on stop. |
| T7 | A revoked or unbound agent keeps working | Continued access | Revoke removes the token (next request is `unauthorized`). Unbind and role changes take effect on the next issuance because the bindings are read from the state on every request. The remote side deletes its files when it is told `unauthorized`. A credential already on disk lives at most its TTL. |
| T8 | The audit write fails | Credentials issued with no record | Fail closed: mint, try to audit, and only answer with credentials if the audit entry was written. |

Not defended: a thief who holds the token and the machine for the whole life of a credential keeps that credential for its TTL after revoke; an attacker with root on the remote machine reads whatever the agent can read. Both are inherent to short-lived credentials and are why the TTLs below matter.

## Design

1. **Request `creds`** (agent token, any listener). Optional field `module` limits issuing to one module. Answer: `Response.Creds` with `env`, `files`, `expires` (earliest expiry), and `roles` (module, role name, expiry, no values) so the client and `credential_process` know what it got. Failed bindings come back as `failed: ["aws/s3-read"]` with no cause text (a cause can name ARNs or accounts of the operator); the cause goes to the audit entry.
2. **Server side** (`App.IssueForControl`, new file `internal/app/remotecreds.go`, registered by `App.RegisterCreds(srv)` in both `serve` paths). Steps: rate limit and per-agent single flight; load the state fresh; the token's agent must exist and be runtime `remote`; call the existing `IssueCredentials(agentID, module)` (same code path as local agents, so layout and env are identical; the id comes from the token, not the request); drop expired bindings (already done there); check the control token still exists after minting (a revoke during the mint wins); write one audit entry `creds.issue` (actor `agent:NAME`, target the agent, detail: roles with their expiry, source address; never a value); only then answer. A partial failure answers `ok` with the roles that worked and a `failed` list, the same semantics as `creds --write`.
3. **Rate limit**: sliding window per agent, 10 per 10 minutes, kept in memory (a restart of `serve` resets it, which is fine: the limit protects the audit log and the cloud APIs, not a secret). Over the limit the answer is `rate limited: retry in Ns`; the first refusal per window is audited as `creds.limited`.
4. **Client** (`control.FetchCreds`): reads URL, pin and token exactly as `heartbeat` does (token file re-read on every call, rotation works), sends `creds`, validates the payload (T5), returns it.
5. **Writer** (`control.WriteCreds`): `DIR/credentials` (default: next to the token file, from `agent.env`; `--dir` overrides), 0700, files 0600, atomic, same names and layout as a local agent (`aws-credentials`, kubeconfig, ...) and `credentials.env` with `${AGENTCTL_CREDENTIALS_DIR}` expanded to that folder (so `AWS_SHARED_CREDENTIALS_FILE` points at it). A manifest `.agentctl-creds.json` (file names and expiry, no values) lets it remove files of roles that were unbound and remove everything it wrote, and nothing else.
6. **Command** `agentctl creds` with no agent name on a joined machine (the operator form `creds AGENT` is unchanged):
   - one-shot: fetches, writes the folder, prints `export` lines (`--format env|dotenv|json`);
   - `--format aws-credential-process`: prints the JSON an AWS SDK expects from `credential_process` (`Version`, `AccessKeyId`, `SecretAccessKey`, `SessionToken`, `Expiration`) for one profile (`--profile`, required when several AWS roles are bound) and writes nothing to disk; `--agent-dir DIR` reads `DIR/agent.env` so it works from `~/.aws/config` where no environment is loaded;
   - `--watch`: the supervisor loop. Fetch, write, sleep until two thirds of the remaining life has passed (a 1 hour credential refreshes at 40 minutes, a 15 minute one at 10) and never later than 60 seconds before expiry, repeat. Errors retry after 30s, doubling to 5 minutes, and the old files are removed once they are expired. `unauthorized` (revoked) removes the files at once and exits 1. `rate limited` waits the time it was told. SIGINT or SIGTERM removes the files and exits 0 (a kill -9 leaves them until they expire).
   Both the remote supervisor and `credential_process` are the same code, `control.SyncCreds` and `control.FetchCreds`.
7. **TTLs** (what the modules already issue; nothing here makes them longer): AWS `session_seconds` of the role, default `modules.aws.max_session_seconds` = 3600, allowed 900 to 43200; GCP `token_lifetime_seconds` default 3600 (60 to 43200, above 3600 needs an org policy exception); GitHub installation token 1 hour (fixed by GitHub); Kubernetes `token_seconds` default 3600 (minimum 600). The refresh rule above means a revoked agent is stopped from getting new credentials immediately and holds old ones for at most the role's TTL; the docs say so and tell operators to lower the TTL of sensitive roles.
8. **Which roles, silent agents, approvals** (the open questions of plan 0023): every role bound to the agent and not expired, because binding is already the allowlist the operator chose; unbind is the way to remove one. A silent agent still gets credentials, because `credential_process` callers do not send heartbeats and the audit plus revoke already cover a stolen token. No operator approval per issue, because unattended refresh is the point. No source-address binding: remote machines sit behind NAT and change address; the source address is in the audit instead.
9. **Also served to other runtimes?** No. `creds` answers only for runtime `remote`; local and Docker agents already read files, and a Docker agent that could pull credentials would widen what a stolen Docker token can do. Refusal text names the reason.

## Rejected alternatives

- **Ship the operator's keys or an admin profile to the remote machine.** One stolen file is the whole account and cannot be scoped per agent. Rejected outright.
- **A long-lived access key per agent (an IAM user, a service-account key, a PAT).** It never expires by itself, so revoke is a manual cloud-side cleanup and every copy on every disk stays valid. Short-lived minting from the operator side gives expiry for free.
- **Let the remote machine mint its own credentials (give it the base role to call AssumeRole).** It would need a standing credential able to assume any of the agent's roles, which is exactly the long-lived secret we are avoiding, and `serve` could not audit or rate limit it.
- **Push credentials from the operator to the remote machine (ssh/scp, agent listening).** Needs an inbound port and a second trust channel on every remote machine; the remote side already dials out to `serve`.
- **Copy files by hand (today).** Does not refresh, so an agent loses access every hour.
- **An agent name in the request.** Lets a compromised agent ask for another's roles; the token is the identity.
- **Heartbeat required, operator approval, source-IP binding, one credential per request type.** See item 8.
- **Return full error text for failed bindings.** Leaks operator-side ARNs and account ids to the remote machine.

## Items

- [x] 1. Plan committed (this file)
- [x] 2. `control`: `Request.Module`, `Response.Creds`, validation, `FetchCreds`, `WriteCreds`, `RemoveCreds`, `SyncCreds`, AWS `credential_process` output
- [x] 3. `app`: `IssueForControl` with rate limit, single flight, fail-closed audit; registered in both serve paths
- [x] 4. `internal/fakes`: strict STS fake (AssumeRole, GetCallerIdentity) for control-channel tests
- [x] 5. CLI: `agentctl creds` on a joined machine (`--write`, `--watch`, `--format`, `--profile`, `--agent-dir`, `--dir`)
- [x] 6. Tests: control-channel tests with the fakes, client writer and loop tests, real-binary end to end against moto
- [x] 7. Docs (`docs/remote-agents.md`, `docs/codemap.md`, reference), index row

## Out of scope

The TUI launch presets and Docker images (PR #28). Credentials for Docker and local agents (unchanged). Per-role TTL caps set by the operator at serve level (follow-up). Windows ACLs for the credentials folder (modes are not enforced there, as for the other files; the docs say so).

## Review and fixes

Self-review while building (no external review yet).

1. **Failed-binding text.** Failure scenario: an AWS `AccessDenied` answer carries the operator's role ARN and account id; returning it would show them to the remote machine. Fix: the answer carries `module/role` names only, the cause goes to the audit entry (clipped to 400 bytes). Test: `TestCredsPartialFailureLeaksNoCause`.
2. **Revoke during a mint.** Failure scenario: a revoke lands while AssumeRole is in flight; the token check happened before. Fix: the control token is checked again after minting. The credential minted in that window still lives its TTL, which is stated in the docs.
3. **Audit failure.** Handled fail closed (T8) through the `credsAudit` hook so a test can force it: `TestCredsFailClosedWhenAuditFails`.
4. **Cleanup of unrelated files.** Failure scenario: `--dir` pointed at a folder that already holds the user's files; "prune everything not in the answer" would delete them. Fix: removal is driven by a manifest of what was written, and the manifest name and `credentials.env` are refused as payload file names. Test: `TestWriteCredsModesLayoutAndRemoval`.
5. **Test race in the watch loop test.** A cancelled context and a ready timer both fired in `select`, so the test sometimes ran a fourth fetch. The fake timer no longer fires after cancel.
6. **Rate limit memory.** The per-agent hit list is trimmed on every call, and agents that stop asking cost one small slice; a `serve` restart resets it (by design, see design item 3).

### Review round 1 (`rv29.md`: no blockers, six should-fix items)

R1. **Clock skew made a hot loop.** Failure scenario: the client clock is ahead of the server by more than the credential's remaining life; `RefreshAt` returned "now", so `--watch` fetched, minted and audited in a loop until the rate limit. Fix: the answer carries `ttl_seconds` (earliest expiry minus the server's own clock) and refresh is scheduled from it (`RefreshAfter`: two thirds, never later than a minute before expiry, never under `MinRefreshWait` = 60s). A server that sends no TTL falls back to `Expires - client now`, and the floor still holds. Errors back off 30s doubling to 5 minutes with plus or minus 25% jitter. Tests: `TestSyncSkewedClientClockNeverLoopsHot` (a day of skew, with and without TTL), `TestRefreshAfterIsBeforeExpiryWithAFloor`, `TestSyncErrorsBackOffWithJitter`, `TestCredsAnswerCarriesServerTTL`.
R2. **A permanently failing binding burned the rate limit.** Failure scenario: an expired GitHub App makes one role fail; the client retried everything every 30s, re-minting the working roles, 20 requests per 10 minutes against a limit of 10. Fix: after a partial answer the client retries only the failed modules (a request with `module`), after 1, 2, 4, 8 and then 10 minutes, merges the result into what it holds and keeps the working credentials until their own refresh. Test `TestSyncFailingBindingDoesNotRemintTheWorkingOnes` runs 4 hours on a fake clock: 7 full fetches (every 40 minutes), every retry module-only, never more than 4 requests in any 10 minute window against the limit of 10, working files never dropped. Known cost: a failing module that also holds working roles (two AWS roles, one failing) re-mints its working role on each retry; the backoff keeps that under the limit.
R3. **A token in its rotation window could fetch credentials.** Failure scenario: a thief holds the pre-rotation token; the owner rotates; for the grace period the thief mints credentials. Fix: the server sets `Request.Superseded` (not wire) when the token is rotated out (`kindOld`) or a new token is waiting for the current one, and `creds` answers `unauthorized: token rotated, use the new token` (not the plain `unauthorized`, so `--watch` does not treat it as a revoke and retries after 2s with the new token the rotation delivered). Cost: a client that cannot store a rotated token (no token file) cannot fetch credentials during a rotation. Test `TestCredsRefusedDuringRotation` (pending rotation, new token works and ends the old one, a rotated-out token inside its grace is refused, the refusals mint nothing and keep the allowance).
R4. **The audit write was a shared hard dependency.** Failure scenario: an operator command holds the workspace lock, so every remote agent's issuance queues behind it, and the agents retry and spend slots. Fix: `Workspace.UpdateWithin` takes the lock without waiting past 2 seconds (`ErrBusy`), the request fails with `try again shortly`, and any request that issued nothing (audit failure, busy lock, non-remote refusal, rotated token) gives its rate-limit slot back. Still fail closed. Tests `TestCredsAuditLockBusyFailsFast`, `TestCredsAuditFailureGivesTheSlotBack`, `TestCredsRefusalForNonRemoteKeepsTheAllowance`. The coupling to the workspace lock is documented.
R5. **`--dir` handling.** Failure scenario: `--dir ~` or a symlink to `/etc` was chmod'ed to 0700 or written through. Fix: `PrepareDir` never changes a folder that exists: it refuses a symlink, a non-folder, a folder of another user and a mode looser than 0700; missing levels are created 0700 one at a time. Test `TestPrepareDirRefusals`.
R6. **File names were a deny-list.** `agent.env` and others could be overwritten with `--dir` pointing at the agent folder. Fix: an allow-list (`aws-credentials`, and `gcp-access-token`, `kubeconfig`, `github-token` with an optional `-ROLE` suffix), applied to the payload and to the manifest on removal. Consequence: files of external plugin modules are not delivered to remote agents (follow-up). Test `TestFileNameAllowList`.
Nits fixed: the slot is no longer spent by a non-remote refusal; idle agents are dropped from the gate maps; the revoke re-check compares the token (`Verify`), not just the agent; `blockedEnv` gained the CA, proxy, `GIT_CONFIG*`, `GIT_SSH` and `PYTHONUSERBASE` names (`AWS_ENDPOINT_URL*` stays allowed because the aws module sets it for a configured endpoint). Not changed: `IssueCredentials` still uses `time.Now()` for binding expiry while the gate uses the injectable clock (harmless outside tests); a role with no expiry (a GitHub `pat`) is refreshed every 30 minutes.

## Verification

Tests added:

- `internal/app/remotecreds_test.go` (real control server on a Unix socket, strict fakes: STS fake, GCP, Kubernetes and GitHub fakes): an agent gets exactly its own roles for all four modules and the other agent's role is never assumed; the answer and the audit contain none of the operator's secrets (AWS key and secret, GCP admin token, kube admin token, GitHub App key) and no issued value; module filter; audit entry has agent, roles, expiry and source; a revoked agent gets `unauthorized` and causes no mint; unbind and an expired binding stop issuing; non-remote agents are refused; a failing binding is reported by name only, cause in the audit; rate limit (10 per 10 minutes per agent, refusals do not mint, one `creds.limited` entry for any number of refusals, other agent unaffected, allowance returns after the window); audit failure issues nothing.
- `internal/control/creds_test.go`: hostile payload refusal (path tricks, reserved names, `LD_*`, `PATH`, `BASH_ENV`, oversize, ...), folder and file modes, `${AGENTCTL_CREDENTIALS_DIR}` expansion, unbound role's file removed, a partial answer keeps files, removal leaves unrelated files; refresh timing (`RefreshAt`) and the loop (refresh at 40 of 60 minutes, files present between refreshes and gone after stop, revoke removes at once, retry backoff 30s doubling to 5m, expired files removed while the server is unreachable, rate limit waits a minute); `credential_process` JSON.
- `internal/cli/creds_remote_test.go`: flag checks, `agent.env` loading (only `AGENTCTL_*`, environment wins).
- `internal/cli/remote_creds_e2e_test.go` (real binary, real TLS listener, real moto container): operator creates an AWS role and binds it; a "remote machine" with no workspace and no AWS keys joins, runs `creds --write` (0600/0700, env lines), uses the credential against moto (`GetCallerIdentity` returns `assumed-role/agentctl-rem--s3-read`), runs `credential_process` with only `--agent-dir`, runs `--watch` and stops it with SIGTERM (files gone), then the operator revokes and the next request is `unauthorized` with no files written; the audit has `creds.issue` and neither it nor serve's stderr holds a secret value.

Commands run: `gofmt -l .`, `go vet ./...` with GOOS linux, windows and darwin, `go test -race ./...`, `make lint`, `make codemap`, `make codemap-check`, `go run ./docs/gen docs/reference`.

Not verified: the live refresh at two thirds of the lifetime against a real clock (covered with a fake clock; the e2e only ran the first fetch and the stop); Windows (modes and signals); Docker agents (not served by design); GCP, GitHub and Kubernetes through the real binary (fakes in the app tests only; moto covers AWS); GitHub `pat` roles (no expiry, documented).

## Follow-ups

- Deliver files of plugin modules through a per-plugin allow-list declared in the module's info.
- An operator-side cap on credential lifetime for remote agents (`control.creds_max_ttl`), so a long role TTL cannot outlive an incident.
- `agentctl doctor` could warn when a remote agent is bound to a `pat` GitHub role.
- A TUI status line for the last `creds.issue` of a remote agent (left out: PR #28 is editing the TUI).
