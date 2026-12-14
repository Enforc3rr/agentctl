# Remote agents: the TLS listener

`agentctl serve` listens on a Unix socket, which only processes on your machine can reach. The network listener is an opt-in second door, over TCP with TLS 1.3, so agents in Docker containers (today) and on other machines (next) can clock in and chat. It is off unless you ask for it.

This is part 1 of Phase 3 (plan [0021](plans/0021-network-listener.md)):

- **#21, this page:** the listener, certificates, pinning, Docker agents that clock in and chat.
- **#22:** managed agents (Claude Code, Codex, BYOK) inside Docker.
- **#23:** enrolling agents on other machines with one-time join tokens.

## Turn it on

```sh
agentctl config set control.listen :7443      # or: agentctl serve --listen :7443
agentctl serve
```

`--listen` wins over the config key. `:7443` listens on every interface; `127.0.0.1:7443` only on this machine. The Unix socket keeps working exactly as before.

On first start `serve` creates a private CA and a server certificate in `.agentctl/tls/`:

| File | What | Mode |
|---|---|---|
| `ca.pem` | CA certificate (public) | 0644 |
| `ca-key.pem` | CA private key, never copied out of this folder | 0600 |
| `server.pem` | server certificate, then the CA certificate | 0644 |
| `server-key.pem` | server private key | 0600 |

(Windows has no file modes; the folder is in your profile.) Keys are ECDSA P-256. The server certificate lasts 90 days and is renewed when 30 days are left, when the list of names changes, or when it no longer matches the CA. A running `serve` renews on the next connection; no restart. The CA lasts 10 years and is never renewed on its own, because that would change the pin on every remote machine; `agentctl doctor` warns when it has under 90 days left.

Names in the certificate: `localhost`, `127.0.0.1`, `::1`, `host.docker.internal`, plus anything you add with `--tls-host NAME` (repeatable) or `control.tls_hosts`:

```sh
agentctl config set control.tls_hosts '[build.example.com, 10.0.0.5]'
```

The client checks the name it dials against these, so a remote machine must use one of them in its URL.

Bring your own certificate with `--tls-cert FILE --tls-key FILE` (PEM; put the CA after the server certificate in the file if clients pin the CA by fingerprint). agentctl does not renew it.

## Pinning on the client

The client side is `AGENTCTL_CONTROL_URL=tls://HOST:PORT` plus a pin. Trust comes only from the pin. The system root store is never used (a public CA could otherwise issue a certificate for your host name), and a `tls://` URL with no pin is an error.

```sh
agentctl serve ca > control-ca.pem        # CA certificate on stdout, fingerprint on stderr
agentctl serve ca --fingerprint           # just the fingerprint
```

On the client, set one of:

- `AGENTCTL_CONTROL_CA=/path/to/control-ca.pem`
- `AGENTCTL_CONTROL_CA_SHA256=15:a3:...` (the CA certificate's SHA-256; hex, with or without colons, with or without a `sha256:` prefix)

With both set, the CA must come from the file and match the fingerprint. With only the fingerprint, the server must send a certificate with that fingerprint in its chain (the generated `server.pem` carries the CA). Only TLS 1.3 is spoken. `agentctl heartbeat`, `inbox`, `reply` (including `--stream`) and the managed-agent supervisor all work over `tls://`, and they re-read the token file on every call, so token rotation works.

Check the fingerprint through a second channel (chat, a ticket) when you copy it to another machine.

## Docker agents

With `control.listen` set in `agentctl.yaml`, `agentctl agent start` for a docker agent:

- issues it a control token, like a local agent;
- writes `control-token` and `control-ca.pem` (the CA certificate only, never a key) into its credentials folder, mounted read-only at `/run/agentctl`;
- sets `AGENTCTL_CONTROL_URL=tls://host.docker.internal:PORT`, `AGENTCTL_CONTROL_CA=/run/agentctl/control-ca.pem` and `AGENTCTL_AGENT_TOKEN_FILE=/run/agentctl/control-token`;
- on Linux adds `--add-host host.docker.internal:host-gateway` (Docker Desktop resolves the name itself).

The plain token is not put in the container's environment (`docker inspect` shows it); it is only in the file, which `refresh` and `agent rotate-token` rewrite. Inside the container, `agentctl heartbeat`, `inbox` and `reply` work if the image contains an `agentctl` binary (a static one: `CGO_ENABLED=0 go build ./cmd/agentctl`). Stop and delete revoke the token as for local agents.

Without `control.listen` a docker agent is unchanged and `agent start` prints one hint. The flag `serve --listen` alone is not seen by `agent start` (a different process), so use the config key for Docker agents.

On Linux the container reaches the host through the Docker bridge address (for example `172.17.0.1`), not through `127.0.0.1`. The listener must therefore bind that address or all interfaces: use `:7443`, not `127.0.0.1:7443`. `agent start` warns when `control.listen` is loopback-only. Then firewall the port (below).

## What the network listener serves

- Only agent requests: heartbeat, send (reply), chat.delta, recv (inbox). Operator requests (`chat.send`, `chat.history`) are refused there, even with a valid operator token. Chat from the operator, the TUI and `agentctl chat` use the local socket, so they need to run on the machine that runs `serve`.
- The same per-agent tokens, so an agent can only read and write its own conversation; the same 2 second pre-auth deadline, 64 connection cap (shared with the socket), 64 KiB line limit and long-poll slot limits.
- Failed-auth throttling per remote IP: 10 failures within a minute block new connections from that IP for a minute. The block happens before the TLS handshake. Nothing is audited per attempt (that would let a scanner fill your audit log); `serve` prints one line to stderr when an IP gets blocked. Tokens are never logged.

## Firewalling

Treat the port as sensitive even though it needs a token:

- Allow it only from the addresses that need it: the Docker bridge subnet for local containers, specific machine addresses for remote ones. Deny everything else (`ufw allow from 172.17.0.0/16 to any port 7443`, or a cloud security group).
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
