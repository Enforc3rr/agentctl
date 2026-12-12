# Clock-in (heartbeats)

agentctl knows whether an agent's process is up. Clock-in tells you whether the agent is doing anything: each agent sends a small heartbeat, `agentctl serve` records it, and `agentctl agent list` and the TUI show it.

```
agent  --heartbeat-->  .agentctl/control.sock  -->  agentctl serve  -->  .agentctl/heartbeats.json
```

Everything lives on one machine. Heartbeats change too often for the shared encrypted state, so they go to per-machine files under `.agentctl/`, which `agentctl init` already git-ignores.

## Quick start

```sh
agentctl serve &                       # keep it running (systemd, tmux, a terminal)
agentctl agent create indexer -- sh -c 'while true; do agentctl heartbeat --state working --task "indexing"; sleep 30; done'
agentctl agent start indexer
agentctl agents
# NAME     KIND    STATUS   ACTIVITY         RUNTIME  ...
# indexer  custom  running  working 4s ago   local    ...
```

## How it works

- `agentctl serve` listens on a Unix socket, `.agentctl/control.sock` in the workspace, mode 0600. It removes a stale socket on start and refuses to start if another `serve` answers on it. Stop it with Ctrl-C or SIGTERM; it closes open connections and removes the socket. Unix sockets also work on Windows 10 and later.
- The socket path must be short: macOS allows about 104 bytes. `serve` prints an error naming the path if it is too long (move the workspace). Starting an agent in such a workspace still works; it just gets no control variables.
- When `agentctl agent start` starts a local agent it makes a random 32-byte token and gives it to the agent in two ways: the file `control-token` in the agent's credentials folder (mode 0600), and the environment variable `AGENTCTL_AGENT_TOKEN`. It also sets `AGENTCTL_CONTROL_URL=unix:///abs/path/.agentctl/control.sock`.
- Only the SHA-256 of the token is stored, in `.agentctl/control-tokens.json`. The token never appears in the shared state, the audit log, `credentials.env` or any output. A token identifies exactly one agent, so an agent cannot clock in as another. `agent stop` and `agent delete` revoke it.
- The protocol is newline-delimited JSON, one request and one response per line:

```
-> {"type":"heartbeat","token":"...","state":"working","task":"indexing"}
<- {"ok":true}
<- {"ok":false,"error":"unauthorized"}
```

  `state` is `idle`, `working` or `blocked`. `task` is optional, control characters are removed and it is cut to 200 characters. The server looks requests up in a handler map keyed by `type`, so other message types (chat, in Phase 2 part 2) can be added.

## Environment variables

| Variable | Meaning |
|---|---|
| `AGENTCTL_CONTROL_URL` | `unix:///abs/path/control.sock` |
| `AGENTCTL_AGENT_TOKEN` | the agent's token, as it was at start |
| `AGENTCTL_CREDENTIALS_DIR` | holds the `control-token` file |

## The heartbeat helper

```sh
agentctl heartbeat [--state working] [--task TEXT] [--every 30s]
```

It needs neither the workspace nor your key, only the two variables above. It reads the token from `$AGENTCTL_CREDENTIALS_DIR/control-token` when that file exists and falls back to `AGENTCTL_AGENT_TOKEN`. Without `--every` it sends one heartbeat. With `--every` it keeps sending until killed; the first heartbeat must succeed, later network failures are reported on stderr and retried, and a rejected token ends it. It exits non-zero when the variables are missing, `serve` is not running, or the server says no.

A shell wrapper around any agent:

```sh
#!/bin/sh
# run-agent.sh: clock in while the real agent runs
agentctl heartbeat --every 30s --state working --task "$AGENT_TASK" &
HB=$!
trap 'kill $HB' EXIT
"$@"
```

Use it as the agent's command: `agentctl agent create bot -- ./run-agent.sh my-agent --flag`. An agent that knows its own state can call `agentctl heartbeat --state blocked --task "waiting for review"` whenever it changes.

## What you see

`agentctl agent list` has an ACTIVITY column: `working 2m ago`, `idle 12m ago`, `silent 15m` when the last heartbeat is older than three times the expected interval, and `-` when the agent never clocked in or is not running. `agent show` adds state, task and last seen. `--json` includes an `activity` object (`state`, `task`, `last_seen`, `silent`) or `null`. The TUI agents list shows the same column and the detail screen shows state and task; it re-reads the heartbeat file on its 3-second refresh.

The expected interval is `clock_in.interval` in `agentctl.yaml` (default `30s`):

```sh
agentctl config set clock_in.interval 1m
```

## Audit

An agent's first heartbeat on a machine writes one `agent.clockin` entry (actor `agent:NAME`). This is safe from the long-running `serve` because it goes through the same locked state update as every other write. Going silent is not audited. Heartbeats themselves never are.

## Security notes

- The socket is 0600, so only your user (and root) can connect; the token adds per-agent identity on top. A process running as the same user can still read an agent's token file: clock-in is for visibility, not a sandbox boundary.
- Requests are limited to 64 KiB per line, 10-second read and write deadlines, and 64 concurrent connections. Bad input gets an error or a closed connection and never stops the server.
- Tokens are compared in constant time. The same `unauthorized` answer is given for an unknown and a wrong token.

## Limits and follow-ups

- Docker agents get no control variables yet. A container cannot reach a host Unix socket without a bind mount that breaks when `serve` restarts (and does not work on Docker Desktop), and a TCP listener needs TLS. Planned: TCP with TLS for Docker and remote agents.
- `agentctl refresh` keeps the token file but does not rotate the token: a running process cannot get a new `AGENTCTL_AGENT_TOKEN`, so rotating would break agents that read the variable. A new token is made on every `agent start`. Planned: rotation once agents are expected to read the file.
- The "went silent" audit entry is not written.
