# Roadmap

## Phase 1 (done)

- Registry of agents, roles, bindings and orphans in an age-encrypted workspace that a team shares through git
- Sandboxes: local process, Docker container, or none
- Built-in modules for AWS, GCP, GitHub and Kubernetes; plugins in any language
- Plan before every change; ask on every delete whether to keep or delete cloud resources; adopt or purge kept resources
- Short-lived credentials, refreshed in place for running agents
- Searchable permission catalogue per module
- TUI and scriptable commands with `--json`
- Create agents and roles from the TUI
- Audit log
- Reverse lookup: which roles and agents hold a permission (`agentctl who`)
- Drift detection (`agentctl sync --check`) and a setup check (`agentctl doctor`)

## Phase 2: clock-in and chat (done for local agents)

Phase 2 makes agents report to agentctl and lets you talk to them.

### Clock-in (heartbeats): done for local agents

Shipped: `agentctl serve` (Unix socket), per-agent tokens, `agentctl heartbeat`, the per-machine heartbeat store, the ACTIVITY column and TUI display, and the first clock-in audit entry. See [clock-in](clock-in.md). Token rotation on `refresh` and the "went silent" audit event followed in plan 0018; the TLS listener for Docker agents is Phase 3 part 1 below.

Today agentctl knows whether an agent's process or container is up, but not whether the agent is doing anything. In Phase 2 each agent clocks in:

- `agentctl serve` runs a small control server (a Unix socket for local agents: done; a TCP port with TLS for remote and Docker agents: to do).
- When an agent starts, it gets two more variables: `AGENTCTL_CONTROL_URL` and `AGENTCTL_AGENT_TOKEN`, a per-agent token written into its credentials folder like any other credential.
- The agent, or a tiny wrapper around it, sends a heartbeat every N seconds: `{agent_id, state: idle|working|blocked, task, timestamp}`. The token proves which agent is calling, so one agent can't clock in as another.
- agentctl keeps the last heartbeat per agent and shows it in `agentctl agents` and the TUI: active, idle for 12 minutes, missed 3 heartbeats, and so on.
- Heartbeats go to a per-machine store under `.agentctl/`. They change too often for the shared encrypted state; only events worth auditing (first clock-in, agent went silent) are written to the audit log.

The pieces Phase 1 already puts in place for this:

- Every agent has a stable `AGENTCTL_AGENT_ID` that never changes, even if its name is reused later.
- Every agent has a private credentials folder (`AGENTCTL_CREDENTIALS_DIR`, mounted read-only at `/run/agentctl` in Docker) where the control token will go.
- `agentctl refresh` already rewrites credentials under running agents, so rotating the control token follows the same path.

### Chat: done for local agents

Shipped: `agentctl chat AGENT` (interactive, or `-m` with `--wait` for scripts), `agentctl inbox` and `agentctl reply` for agents, the `c` conversation pane in the TUI, per-machine conversation files under `.agentctl/chat/`, an operator token for the operator side, and reference clients in Python, Go and a Claude Code wrapper in `examples/chat/`. See [chat](chat.md).

Follow-ups:

- TCP with TLS, so Docker agents can chat: done in Phase 3 part 1 (below); remote machines follow in part 3.
- Unread-reply marker in the agents list and the TUI.
- A better Claude Code bridge: streaming replies, a per-conversation session id instead of `--continue`, and tool approvals from the chat.
- Time-based retention for conversation files (size is bounded by rotation); optional encryption at rest.
- Operator token rotation without restarting `serve`.

## Phase 3: Docker and remote agents

Phase 3 takes agents off the operator's machine, in three pull requests:

1. **#21, the TLS listener (this phase's first part).** `agentctl serve --listen ADDR` (or `control.listen`): TLS 1.3, a private CA under `.agentctl/tls/`, clients that pin the CA, agent requests only on the network, failed-auth throttling, `agentctl serve ca`, a `doctor` check, and docker agents that get a token, the CA and `tls://host.docker.internal:PORT` so they can heartbeat and chat. See [remote agents](remote-agents.md) and plan [0021](plans/0021-network-listener.md).
2. **#22, managed agents in Docker.** Claude Code, Codex and BYOK agents running inside a container, supervised the same way as local ones, over the listener from #21.
3. **#23, remote agent enrolment.** One-time join tokens so an agent on another machine can enrol without access to the workspace folder, then clock in and chat over the same listener.

### Also planned

- A database backend for teams that outgrow a single encrypted file.
- More modules as plugins: Slack, Vault, Postgres roles, Azure.

Ideas and pull requests are welcome; see [CONTRIBUTING.md](../CONTRIBUTING.md).
