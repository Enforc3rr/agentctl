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

- `agentctl serve` listens on a Unix socket, `.agentctl/control.sock` in the workspace, mode 0600. A lock file (`serve.lock`) keeps a second `serve` out. A socket file left by a crashed `serve` (connection refused) is removed on start; anything else at that path, such as a regular file or a socket that cannot be probed, is left alone and `serve` refuses to start. (On Windows there is no lock file; the liveness check alone is used.) Stop it with Ctrl-C or SIGTERM; it closes open connections and removes the socket. Unix sockets also work on Windows 10 and later.
- The socket path must be short: macOS allows about 104 bytes. `serve` prints an error naming the path if it is too long (move the workspace). Starting an agent in such a workspace still works; it just gets no control variables.
- When `agentctl agent start` starts a local agent it makes a random 32-byte token and gives it to the agent in two ways: the file `control-token` in the agent's credentials folder (mode 0600), and the environment variable `AGENTCTL_AGENT_TOKEN`. It also sets `AGENTCTL_CONTROL_URL=unix:///abs/path/.agentctl/control.sock`.
- Only the SHA-256 of the token is stored, in `.agentctl/control-tokens.json`. The token never appears in the shared state, the audit log, `credentials.env` or any output. A token identifies exactly one agent, so the server attributes a heartbeat to the agent whose token it carries. This stops one user's agent or script from clocking in as another, not a process running as the same user as the agent, which can read other agents' token files (see security notes). `refresh` and `agent rotate-token` replace it (see Rotating tokens). `agent stop` and `agent delete` revoke it, old hashes included (a failure to do so is printed on stderr). `agent start` issues the token only once the start can go ahead, so starting an agent that is already running leaves its token alone, and a start that fails revokes the new one. A token is not revoked when an agent exits or crashes on its own; it stays valid until the next stop, delete or start.
- The protocol is newline-delimited JSON, one request and one response per line:

```
-> {"type":"heartbeat","token":"...","state":"working","task":"indexing"}
<- {"ok":true}
<- {"ok":false,"error":"unauthorized"}
```

  `state` is `idle`, `working` or `blocked`. `task` is optional, control characters are removed and it is cut to 200 characters. The server looks requests up in a handler map keyed by `type`, so other message types can be added; [chat](chat.md) uses the same server and the same per-agent token.

## Environment variables

| Variable | Meaning |
|---|---|
| `AGENTCTL_CONTROL_URL` | `unix:///abs/path/control.sock`, or `tls://host:port` for the [network listener](remote-agents.md) (then also `AGENTCTL_CONTROL_CA` or `AGENTCTL_CONTROL_CA_SHA256`) |
| `AGENTCTL_AGENT_TOKEN` | the agent's token, as it was at start (a fallback for when there is no file; it goes stale after a rotation) |
| `AGENTCTL_AGENT_TOKEN_FILE` | path of the `control-token` file, which always holds the current token |
| `AGENTCTL_CREDENTIALS_DIR` | the folder that holds the `control-token` file |

## The heartbeat helper

```sh
agentctl heartbeat [--state working] [--task TEXT] [--every 30s]
```

It needs neither the workspace nor your key, only the two variables above. It reads the token file (`AGENTCTL_AGENT_TOKEN_FILE`, else `$AGENTCTL_CREDENTIALS_DIR/control-token`) on every request and falls back to `AGENTCTL_AGENT_TOKEN` only when there is no file. Without `--every` it sends one heartbeat. With `--every` it keeps sending until killed. Failures, including `serve` not running yet (even for the first heartbeat), are reported on stderr and retried; only an `unauthorized` answer (wrong or revoked token) ends it. Without `--every`, or when the variables are missing, it exits non-zero on any failure.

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

Each run's first heartbeat writes one `agent.clockin` entry (actor `agent:NAME`, with the host name). The heartbeat is cleared on start, stop and delete, so a restarted agent shows `-` until it clocks in. If the audit write fails, it is retried on the agent's next heartbeat. `serve` re-opens the workspace (re-reads `agentctl.yaml` and checks the recipients tripwire) before each audit write, so team changes made while it runs are respected. Entries of deleted agents are pruned when a new agent first clocks in. Heartbeats themselves never are. See Silence below for `agent.silent` and `agent.back`.

## Rotating tokens

`agentctl refresh` (every running agent) and `agentctl agent rotate-token NAME [--grace 10m]` issue a new token to each running local agent. The new token is written to the `control-token` file at once (temp file, fsync, rename, mode 0600) and works immediately. The old token keeps working for the grace period, `clock_in.token_grace` in `agentctl.yaml` (default `10m`; `agentctl config set clock_in.token_grace 1h`). The expiry is stored with the old hash in `.agentctl/control-tokens.json`, so a restart of `serve` does not extend it and drops it; at most 5 old hashes are kept per agent. Each rotation writes an `agent.token.rotate` audit entry with the agent name and the grace period, never a token; `refresh` batches all agents into one write, and a rotation is audited even if a later step failed.

Rotation takes the same per-workspace lock (`control.lock`) as start, stop and revoke, and does everything inside it: check the agent is running, write the new token file, then store the new hash with the old one and its expiry. It never creates a token for an agent that has none, so a rotation racing `agent stop` cannot leave a valid token behind. If the file cannot be written (on Windows the rename is retried a few times while an agent has the file open) the hash is not changed and the old token stays current.

**Custom agents must read the token file.** `refresh` rotates by default. Agents pick the new token up without a restart only if they read the file (`AGENTCTL_AGENT_TOKEN_FILE`, or `control-token` in `AGENTCTL_CREDENTIALS_DIR`) on every request. `agentctl heartbeat/inbox/reply`, the managed-agent supervisor and the chat examples do. A client that only reads `AGENTCTL_AGENT_TOKEN` keeps the token it started with and is rejected once the grace period ends (`heartbeat --every` then exits on `unauthorized`). `refresh` says so when it rotates; pass `agentctl refresh --no-rotate` to leave tokens alone. An empty or unreadable token file is an error: clients do not fall back to the environment copy, which is stale after a rotation. A stopped agent has no token, so `rotate-token` says so and `refresh` skips it. Docker agents get a token (and so rotation) when the network listener is on: see [remote agents](remote-agents.md).

**Remote agents** cannot have their token file rewritten by the operator, so a rotation mints the new token once and hands it to the agent with its next request (see [remote agents](remote-agents.md#rotation-and-revoke)): `refresh` and `rotate-token` queue it, the audit entry says `queued`, the old token works until the agent first uses the new one or the grace period ends, and a rotation never evicts a holder of the current token (use `revoke`). `agentctl agent revoke NAME` removes an agent's token for any runtime.

Format note: `control-tokens.json` has a `version` field (now 3: join tokens and queued rotations were added; 2 added rotation). Binaries from before rotation cannot read it and would start the file over, which revokes every token, so upgrade every `agentctl` on the machine together. This binary refuses to load a file with a newer version instead of overwriting it.

## Silence

While `serve` runs, it checks every `clock_in.interval` (re-read from `agentctl.yaml` on each check). A running agent that has clocked in and whose last heartbeat is older than three times the interval (the same rule as the `silent` column) gets one `agent.silent` entry (actor `agentctl serve`) per silence episode. When it clocks in again it gets `agent.back`, with how long it was silent (from its last heartbeat before the gap to the first one after). Agents that are stopped, deleted or never clocked in are never silent, and a restarted agent starts clean. In particular an agent that crashes before its first heartbeat is never reported; use `agent list` to spot it.

Heartbeats cannot arrive while `serve` is down, so after a restart silence is measured from the later of the last heartbeat and the moment `serve` started: nothing is declared silent until three intervals after start.

Open episodes are kept in `.agentctl/silence.json`. The file is written with the episode marked pending before the audit entry and settled after it. If `serve` is killed in between, the next start looks for the entry among the newest audit records and only logs it again if it is absent, so a restart does not repeat a silence. If the file cannot be saved, nothing is logged and the check backs off for 5 minutes. Like the first clock-in, the audit write re-opens the workspace, and all agents found in one check go into one update; if it fails, the check is retried on the next interval. Without `serve` running nothing is detected.

## Security notes

- On Unix the socket is mode 0600 inside the 0700 `.agentctl` folder, so other users cannot connect. On Windows file modes do not restrict a socket; access depends on the folder's ACL.
- Tokens separate agents from each other only against other users. Every agent's `control-token` file sits under `.agentctl/agents/<id>/credentials/` and the environment of a process is readable by the same user, so any process running as your user can read another agent's token and clock in as it. Clock-in is for visibility, not a sandbox boundary.
- Requests are limited to 64 KiB per line, a 2-second deadline before the first valid request and 10 seconds after, and 64 concurrent connections; further connections get a `server busy` answer and are closed at once. A failed authentication closes the connection. A panic in one connection is recovered and does not end the server.
- Tokens are compared in constant time and the same `unauthorized` answer is given for an unknown and a wrong token.
- A module cannot write a file named `control-token`; the name is reserved.

## Limits and follow-ups

- Docker agents get control variables only when the opt-in TLS listener is configured (`control.listen`); a container cannot reach the host Unix socket. See [remote agents](remote-agents.md). Remote machines (enrolment with one-time join tokens) are Phase 3 part 3.
- Chat shares this server and its limits; see [chat](chat.md).
