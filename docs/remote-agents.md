# Remote agents: the TLS listener

`agentctl serve` listens on a Unix socket, which only processes on your machine can reach. The network listener is an opt-in second door, over TCP with TLS 1.3, so agents in Docker containers and on other machines can clock in and chat. It is off unless you ask for it.

This is part 1 of Phase 3 (plan [0021](plans/0021-network-listener.md)):

- **#21, this page:** the listener, certificates, pinning, Docker agents that clock in and chat.
- **#22:** managed agents (Claude Code, Codex, BYOK) inside Docker (done; see [managed agents](managed-agents.md#running-in-docker)).
- **#23, [enrolling agents on other machines](#enrolling-a-remote-agent) with one-time join tokens** (plan [0023](plans/0023-remote-enrolment.md)).
- **#29, [cloud credentials for remote agents](#cloud-credentials-for-remote-agents)** over the same channel (plan [0029](plans/0029-remote-agent-credentials.md)).

## Turn it on

```sh
agentctl config set control.listen :7443      # or: agentctl serve --listen :7443
agentctl serve
```

Opening a port is a per-machine decision, so `control.listen` (and the other `control.*` keys) are stored in `.agentctl/control.json`, which is never committed. A `control` section in the shared `agentctl.yaml` is ignored with a warning (from `serve`, `agent start` and `doctor`): pulling a teammate's config can never open a port on your machine. `--listen` wins over the stored value. `:7443`, `0.0.0.0` and `::` listen on every interface, and `serve` prints a warning saying so; `127.0.0.1:7443` listens only on this machine. The Unix socket keeps working exactly as before.

On first start `serve` creates a private CA and a server certificate in `.agentctl/tls/`:

| File | What | Mode |
|---|---|---|
| `ca.pem` | CA certificate (public) | 0644 |
| `ca-key.pem` | CA private key, never copied out of this folder | 0600 |
| `server.pem` | server certificate, then the CA certificate | 0644 |
| `server-key.pem` | server private key | 0600 |

On Windows these modes are not enforced (Go cannot set them there) and agentctl does not set ACLs: the folder is protected only by the ACLs your user profile gives it, so keep the workspace inside your profile and do not share or sync it.  Keys are ECDSA P-256. The server certificate lasts 90 days and is renewed when 30 days are left, when the list of names changes, or when it no longer matches the CA. A running `serve` renews on the next connection; no restart. The CA lasts 10 years and is never renewed on its own, because that would change the pin on every remote machine; `agentctl doctor` warns when it has under 90 days left.

Names in the certificate: `localhost`, `127.0.0.1`, `::1`, `host.docker.internal`, plus anything you add with `--tls-host NAME` (repeatable) or `control.tls_hosts`:

```sh
agentctl config set control.tls_hosts '[build.example.com, 10.0.0.5]'
```

The client checks the name it dials against these, so a remote machine must use one of them in its URL.

Bring your own certificate with `--tls-cert FILE --tls-key FILE --tls-ca FILE` (or `control.tls_cert`, `control.tls_key`, `control.tls_ca`). The CA is required: `serve` checks that it signed the certificate, `agentctl serve ca` prints it, and Docker agents get that CA in their credentials folder instead of the generated one. agentctl does not renew your certificate; `doctor` warns when it is near expiry.

## Pinning on the client

The client side is `AGENTCTL_CONTROL_URL=tls://HOST:PORT` plus a pin. Trust comes only from the pin. The system root store is never used (a public CA could otherwise issue a certificate for your host name), and a `tls://` URL with no pin is an error.

```sh
agentctl serve ca > control-ca.pem        # CA certificate on stdout, fingerprint on stderr
agentctl serve ca --fingerprint           # just the fingerprint
```

On the client, set one of:

- `AGENTCTL_CONTROL_CA=/path/to/control-ca.pem`
- `AGENTCTL_CONTROL_CA_SHA256=15:a3:...` (the SHA-256 of the CA certificate, or of the server's own certificate; hex, with or without colons, with or without a `sha256:` prefix)

With both set, the anchor must come from the file and match the fingerprint. With only a fingerprint, the server must send a certificate with that fingerprint in its chain (the generated `server.pem` carries the CA). A CA fingerprint trusts what that CA signed for the name you dial. A leaf fingerprint trusts exactly that certificate, and only while it is inside its validity period and valid for the name you dial; it stops working when you renew the certificate, so prefer pinning the CA. Only TLS 1.3 is spoken. `agentctl heartbeat`, `inbox`, `reply` (including `--stream`) and the managed-agent supervisor all work over `tls://`, and they re-read the token file on every call, so token rotation works.

Check the fingerprint through a second channel (chat, a ticket) when you copy it to another machine.

## Docker agents

With `control.listen` set on this machine, `agentctl agent start` for a docker agent:

- issues it a control token, like a local agent;
- writes `control-token` and `control-ca.pem` (the CA certificate only, never a key) into its credentials folder, mounted read-only at `/run/agentctl`;
- sets `AGENTCTL_CONTROL_URL=tls://host.docker.internal:PORT`, `AGENTCTL_CONTROL_CA=/run/agentctl/control-ca.pem` and `AGENTCTL_AGENT_TOKEN_FILE=/run/agentctl/control-token`;
- on Linux adds `--add-host host.docker.internal:host-gateway` (Docker Desktop resolves the name itself).

The plain token is not put in the container's environment (`docker inspect` shows it); it is only in the file, which `refresh` and `agent rotate-token` rewrite. Inside the container, `agentctl heartbeat`, `inbox` and `reply` work if the image contains an `agentctl` binary (a static one: `CGO_ENABLED=0 go build ./cmd/agentctl`). Stop and delete revoke the token as for local agents.

Managed agents (Claude Code, Codex, BYOK) can run in Docker through this listener: see [managed agents in Docker](managed-agents.md#running-in-docker).

Without `control.listen` a docker agent is unchanged and `agent start` prints one hint. The flag `serve --listen` alone is not seen by `agent start` (a different process), so use the config key for Docker agents. The token file is mode 0644 like the other credential files of a docker agent: the container may run as another uid, and the 0700 agent folder above keeps other host users out.

On Linux the container reaches the host through the Docker bridge gateway address, not through `127.0.0.1`. The listener must therefore bind that address or all interfaces (`:7443`, not `127.0.0.1:7443`). Find the address with `docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}'` (and the same for any custom network the agent uses); binding that one address, for example `--listen 172.17.0.1:7443`, avoids exposing the port elsewhere. `agent start` warns when `control.listen` is loopback-only. Then firewall the port (below).

## Enrolling a remote agent

An agent on a machine agentctl does not manage has runtime `remote`. It never sees your workspace. It gets a control token by exchanging a one-time join token over the TLS listener, and from then on it clocks in and chats like any other agent.

Walkthrough. On the operator machine (where `serve` runs):

```sh
agentctl config set control.listen :7443                    # once; a remote agent cannot be created without it
agentctl config set control.tls_hosts '[hub.example.com]'   # the name the remote machine will dial; goes into the certificate
agentctl serve                                              # keep it running
agentctl agent create builder --runtime remote
agentctl agent enroll builder                               # --ttl 15m (default, max 24h), --url tls://host:port
```

`enroll` prints one command (the notes go to stderr, so stdout is just the command; `--json` prints the URL, token, fingerprint and expiry as fields instead):

```
AGENTCTL_JOIN_TOKEN=3f9c...e1 agentctl join tls://hub.example.com:7443 --ca-sha256 15:a3:...
```

The token is in the environment, not in the arguments, so `ps` on the remote machine does not show it. It is still in that shell's history: start the line with a space if your shell ignores space-prefixed commands (`HISTCONTROL=ignorespace` in bash), or use `agentctl join --token-file FILE` or `--token-stdin`. `--token TOKEN` still works but prints a warning. If the agent already has a control token, `enroll` refuses unless you pass `--force` (or `--yes`), because the join replaces that token and cuts the live agent off.

The URL is `--url`, else the first `control.tls_hosts` name (or the listen host, if it names one address) with the listen port. The fingerprint is that of the CA (the one in `control.tls_ca` if you bring your own certificate). On the remote machine, which needs only the `agentctl` binary:

```sh
AGENTCTL_JOIN_TOKEN=3f9c...e1 agentctl join tls://hub.example.com:7443 --ca-sha256 15:a3:...     # or --ca control-ca.pem
set -a; . ~/.config/agentctl/agents/builder/agent.env; set +a
agentctl heartbeat --state working --task "building"
agentctl inbox --wait 25s        # and: agentctl reply "done"
```

`join` writes three files into `--dir` (default: your user config folder, `agentctl/agents/<agent name>`; created 0700): `control-token`, `control-ca.pem` (the pinned CA, public) and `agent.env`, all 0600 (an existing folder is tightened to 0700). The token file is written first (temp file, then rename), so a later failure never loses it with `AGENTCTL_CONTROL_URL`, `AGENTCTL_CONTROL_CA` and `AGENTCTL_AGENT_TOKEN_FILE`. It refuses to overwrite an existing `control-token` unless you pass `--force`. When the folder is only known from the join answer (no `--dir`) and a token is already there, the join has already used up the join token, so the new control token is kept beside it as `control-token.new` rather than lost (the old token no longer works; move the new file over it. A later successful join removes the leftover). From the operator machine, `agentctl chat builder` works as for any agent (chat stays on the local socket), and `agent list` shows runtime `remote` with its clock-in state: `working`, `idle`, or `silent` when heartbeats stop, with the usual `agent.silent` and `agent.back` audit entries. A remote agent counts as `running` once it has joined; before that it is `created`, and after a revoke `stopped`. `agent start` and `agent stop` do not apply to it (they say so); use `enroll` and `revoke`. In the TUI, `e` on a remote agent shows a fresh join command.

### What a join token is

- 256 random bits; only its SHA-256 is stored, in `.agentctl/control-tokens.json` next to the control tokens (same lock and atomic write; the file is now format version 3, and an older `agentctl` refuses it instead of wiping it).
- Single use, expires (`--ttl`, default 15 minutes), and bound to the agent it was issued for. One unused join token per agent: a new `enroll` voids the earlier one.
- Expired, used, unknown, voided and misdirected tokens all get the same answer, `invalid or expired join token`. It is a pre-auth request, so each failure counts in the failed-auth throttle of the listener, like a wrong token.
- `join` is served only on the network listener; the Unix socket refuses it.
- Joining an agent that already has a control token replaces it: the old token stops working at once (`agent.join` says `replaced the agent's existing control token`). Use this to recover a lost token file. If you only want to cut access, use `revoke`.
- Audit: `agent.enroll` (agent and lifetime, never the token) and `agent.join` (the remote address, and whether it replaced a token). If the `agent.join` entry cannot be written, the join is refused and the agent's previous token state is restored (the join token is spent; enrol again).

### Rotation and revoke

`agentctl refresh` and `agent rotate-token` cannot write the file on a machine they do not control. For a remote agent they start a rotation: a new token T2 is minted once, at that moment. Its hash goes into `control-tokens.json` (as `next`, valid for the grace period, `clock_in.token_grace`, default 10 minutes) and its plaintext into a 0600 file in `.agentctl/rotations/`, so a `serve` restart does not lose it. Then:

- A request made with the current token T1 that says it can store a token (heartbeat, inbox, reply, the managed-agent supervisor: any client that keeps its token in `AGENTCTL_AGENT_TOKEN_FILE`) is answered with T2, and the client writes it atomically to that file. A lost answer or a crash before the write changes nothing: the next request with T1 gets the same T2 again. Serve never mints on a request.
- The first request that uses T2 makes it the current token and ends T1 at once, with no further grace. The grace period only covers the time before the agent picks T2 up. T2's file is deleted then, on revoke, and when the grace period ends.
- If the grace period ends and T2 was never used, the rotation is abandoned: T2 is discarded and T1 stays current (run the rotation again, or revoke).
- `can_rotate` in the request is only a hint from the client; nothing depends on it for safety.

Rotation does not evict a thief who already holds the current token. Whoever uses T2 first wins, and a thief that replays T1 gets the same T2 as the agent. If a token leaked, use `agentctl agent revoke NAME`, then `agent enroll` and `join` again: that cuts every holder off and gives only the new agent a token.

`agentctl agent revoke NAME` removes the control token (old hashes and a pending rotation too) and any unused join token of an agent of any runtime and clears its heartbeat; its next request is refused. It is audited as `agent.revoke`. It does not stop a running local agent and does not revoke cloud credentials already issued to it (they expire on their own).

### Threat model for enrolment

- The join token is a bearer secret until used: whoever presents it first becomes the agent. Keep its lifetime short, send the command over a channel you trust, and use it right away; `--ttl` bounds the exposure, and `revoke` voids it. Anyone who can read the command (shell history, chat logs) can use it until it expires or is used, so prefer a short `--ttl`, and check `agent.join` in the audit log (it shows the source address) after you expect the join.
- The CA fingerprint is what stops a man in the middle: the client sends the join token only to a server whose certificate chains to the pinned CA, and the control token comes back over that same connection. The fingerprint is not secret, but it needs integrity: it must reach the remote machine from you, not from the network path the join will use. An attacker who can rewrite your message (both the host and the fingerprint) can impersonate the server and capture the join token. The command printed by `enroll` has both, so send it as one message over a channel you trust, and if the channel is weak, read the fingerprint back over a second one (`agentctl serve ca --fingerprint` shows it).
- A failed pin means nothing was sent: the client verifies the server certificate before it writes the token.
- A guessed join token is infeasible (256 bits) and guessing is throttled. A token that is not 64 hex digits is refused before any file is read.
- After the join the remote machine holds a control token with the same power as any agent token (see below): it can only clock in and read and write its own conversation. Cloud credentials are a separate, per-request grant: see the next section.

## Cloud credentials for remote agents

A remote agent gets the same short-lived credentials as a local agent (AWS STS sessions, GCP access tokens, GitHub installation tokens, Kubernetes tokens), over its own authenticated connection, with no file copied by hand and no long-lived secret on the remote machine. Run this on the joined machine (load `agent.env` first, or pass `--agent-dir`):

```sh
agentctl creds --write                  # one shot: writes the folder, prints nothing secret
agentctl creds --watch                  # keeps the files fresh; removes them when stopped or revoked
eval "$(agentctl creds)"                # one shot, then export AWS_SHARED_CREDENTIALS_FILE, AWS_PROFILE, ...
```

The folder is `credentials/` next to the token file (`--dir` changes it), mode 0700 with 0600 files. A folder that already exists is never changed: it is refused if it is a symbolic link, belongs to another user or is looser than 0700, and missing levels are created 0700. Only these file names are accepted from the server: `aws-credentials`, `gcp-access-token`, `kubeconfig`, `github-token` and their `-ROLE` variants (files of external plugin modules are not delivered), with the same names and layout as for a local agent (`aws-credentials`, `kubeconfig`, `gcp-access-token`, `github-token`, ...) and a `credentials.env` that points `AWS_SHARED_CREDENTIALS_FILE`, `KUBECONFIG` and the rest at it. A `.agentctl-creds.json` manifest (file names and expiry, no values) lets it clean up exactly what it wrote. `--module aws` limits the request to one module. For a program that is not under `--watch`, use AWS `credential_process`; the SDK caches the answer until `Expiration`:

```ini
# ~/.aws/config on the remote machine
[profile s3-read]
credential_process = agentctl creds --format aws-credential-process --profile s3-read --agent-dir /home/me/.config/agentctl/agents/builder
```

What the server does with a `creds` request:

- The agent is the one the control token belongs to; the request has no agent field and cannot name another. Only agents with runtime `remote` are served; local and Docker agents keep reading the files agentctl writes.
- It issues for every binding of that agent that has not expired, minting fresh each time through the same code as `agentctl creds AGENT` (AssumeRole, service-account impersonation, an installation token, a TokenRequest). The operator's own credentials are only used to mint; they are never in the answer. A binding that fails comes back as its `module/role` name only, with no cause (a cause can name your accounts); the cause is in the audit log.
- It is rate limited per agent: 10 issuances per 10 minutes, one at a time. Over the limit the answer is `rate limited: retry in Ns` and the first refusal per window is audited as `creds.limited`, so a stolen token cannot fill the log (at most about 11 entries per agent per 10 minutes).
- Every issuance is audited as `creds.issue` (actor `agent:NAME`, source address, each `module/role` with its expiry, never a value). If the entry cannot be written, nothing is issued.

Refresh and removal on the remote side (`--watch`): fetch, write, sleep until two thirds of the remaining life has passed (a 1 hour credential refreshes at 40 minutes, a 15 minute one at 10; never later than a minute before expiry and never less than a minute after the last fetch), repeat. The remaining life is the server's (`ttl_seconds`), so a wrong clock on the remote machine cannot cause a refresh loop. After an error it retries after 30 seconds, doubling up to 5 minutes with jitter, and removes files that expired in the meantime. If one binding keeps failing, only that module is requested again, after 1, 2, 4, 8 and then 10 minutes, while the credentials that work stay in place until their own refresh. SIGINT or SIGTERM removes them and exits 0. `unauthorized` (revoked) removes them at once and exits 1. A `kill -9` leaves the files until they expire, and there is no protection against root on the remote machine. On Windows the file modes are not enforced.

### Lifetimes and revocation

| Module | Credential lifetime (default) | Set by |
|---|---|---|
| aws | 3600 s | role `session_seconds` or `modules.aws.max_session_seconds`; 900 to 43200 |
| gcp | 3600 s | role `token_lifetime_seconds`; 60 to 43200 (above 3600 needs an org policy exception) |
| github | 1 hour | fixed by GitHub for installation tokens (a `pat` role has no expiry: avoid it for remote agents) |
| kubernetes | 3600 s | role `token_seconds`; minimum 600 |

`agent revoke`, `agent delete`, an unbind and an expired binding stop new issuance at once: the token or the binding is checked on every request, and a revoke that lands while a credential is being minted wins. A credential that was already issued works until its own lifetime ends, so lower the lifetime of sensitive roles. While a rotation is open, or in a rotated-out token's grace window, `creds` is refused with `unauthorized: token rotated, use the new token` (the client picks up the new token the normal way and retries within seconds); a client that cannot store a rotated token cannot fetch during that time. A request that fails because the audit entry could not be written (the workspace lock is held for more than 2 seconds, or the disk is full) answers `try again shortly` and does not use up the agent's allowance; issuance therefore depends on the workspace lock being free, as every audited operation does. A silent agent still gets credentials (callers of `credential_process` send no heartbeats), and there is no approval step or source-address binding: the audit log has the source address, and revoke is the control.

Threats and rejected alternatives (shipping operator keys, long-lived per-agent keys, minting on the remote side) are in plan [0029](plans/0029-remote-agent-credentials.md).

## What the network listener serves

- Agent requests: heartbeat, send (reply), chat.delta, recv (inbox), `creds` (remote agents only, above), plus the one pre-auth request `join` (above). Operator requests (`chat.send`, `chat.history`) are refused there, even with a valid operator token. Chat from the operator, the TUI and `agentctl chat` use the local socket, so they need to run on the machine that runs `serve`.
- The same per-agent tokens, so an agent can only read and write its own conversation; the same 2 second pre-auth deadline, 64 KiB line limit and long-poll slot limits.
- Its own connection cap: 32 network connections, separate from the socket's 64, so nobody on the network can use up the slots of local agents and `agentctl chat`. One source may also hold at most 8 connections that have not authenticated yet (2 once it is blocked).
- Failed-auth throttling per source: 10 failures within a minute block the source for a minute. A failure is a wrong token, a refused join, an operator request, bad JSON, a failed TLS handshake, a pre-auth timeout, or a hang-up before authenticating. A source is an IPv4 address (IPv4-mapped IPv6 counts as IPv4) or an IPv6 /64. The table of sources is bounded; when it is full the oldest idle entry is evicted, so new sources are still tracked and expired entries are pruned on a timer.
- A blocked source is not cut off. It still gets one short (1 second), single-request connection at a time, and a valid token on that connection works normally. Only unauthenticated attempts are limited, because on Docker Desktop and behind any NAT every container shares one source address: refusing connections by address would let one compromised container lock out all the others and the host. A request with a valid token is never refused by the throttle.
- Nothing is audited per attempt (that would let a scanner fill your audit log); `serve` prints one line to stderr when a source gets blocked. Tokens are never logged.

## Firewalling

Treat the port as sensitive even though it needs a token:

- Allow it only from the addresses that need it: the subnets of the Docker networks your agents use, specific machine addresses for remote ones. Deny everything else. Find the subnets with `docker network ls` and `docker network inspect NAME`, or allow the Docker interfaces (`docker0` and the `br-*` bridges) rather than one range, for example `ufw allow in on docker0 to any port 7443`; the default bridge is not the only one (compose and custom networks use other ranges). Add a cloud security group on top for remote machines.
- Do not expose it to the internet. Put it behind a VPN or an SSH tunnel for remote machines, if you can.
- If heartbeats time out from a container while `serve` is listening, a host firewall is usually dropping traffic from the Docker bridge to the host.

## Threat model

Protected against:

- A network observer or active attacker between the agent and `serve`: TLS 1.3 with a pinned CA gives confidentiality and server authentication. A public CA, or a different CA of yours, cannot impersonate the server.
- A guessed or stolen request without a token: refused, and throttled per IP.
- One agent reading another's chat or clocking in as it: the agent id comes from the token.
- Someone on the network using chat as the operator: operator requests are refused on TCP.

Not protected against:

- Anyone who can read an agent's token file (host root, other local users with access to the credentials folder, a compromised container) can act as that agent until the token is rotated or the agent stopped. Docker credential files are 0644 inside a 0700 agent folder so a non-root container user can read them.
- Anyone who gets `ca-key.pem` can mint certificates the pins trust. It never leaves `.agentctl/tls/`; do not back that folder up to shared places.
- Denial of service by a determined attacker who can reach the port (the connection cap is shared with the socket). Use the firewall.
- A stolen CA pin is not a secret: it is public information. It only decides whom the client trusts.

## Troubleshooting

- `no pinned CA for tls:// control URL`: set `AGENTCTL_CONTROL_CA` or `AGENTCTL_CONTROL_CA_SHA256`.
- `the server's certificate is not from the pinned CA`: you pinned another workspace's CA, or `.agentctl/tls` was deleted and recreated; copy the CA again.
- `not valid for NAME`: the URL's host is not in the certificate; add it with `--tls-host` or `control.tls_hosts` and restart `serve`.
- `agentctl doctor` shows the listener address, certificate names, expiry and the CA fingerprint.
