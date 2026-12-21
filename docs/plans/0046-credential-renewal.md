# 0046: Keep a running agent's cloud access fresh

- **PR:** #46 (branch `renewal`)
- **Status:** in progress
- **Area:** `internal/app`, `internal/cli`, `internal/agentrun`, `internal/tui`, `docs/runtimes.md`, `docs/managed-agents.md`

## Goal

An agent's cloud credentials last about an hour and only `agentctl refresh` renews them, by hand. A scheduled agent (#44) therefore loses its cloud access after an hour. Renewal must be automatic, also with the TUI closed and without `agentctl serve`.

## Design

- **One small host process per running managed agent**, started by `agent start` for local and Docker agents that have a role. It re-issues the agent's credential files at two thirds of their lifetime, with backoff on failure. Doing this in `serve` was rejected: schedules run without it. Doing it in the supervisor was rejected: in Docker it has no access to the workspace, and must not get any.
- **The agent gains nothing**: no operator identity reaches its environment or folder, and no secret appears in arguments or logs.
- **It ends with the agent** and never writes after a stop has removed the credentials (same control lock as #45). A per-agent lock prevents two copies.
- **Changed, new and expired bindings** are picked up at the next renewal.
- **The encrypted state is read, not rewritten**, on renewal; the audit log gets one entry when renewal starts failing and one when it recovers.
- **A failing renewal is visible**: in agent.log, `agent show` and the agents list, with the fix (for example, sign in again).
- **Sleep**: wall time is re-checked at least every 30 s, and a scheduled run with expired credentials waits up to 30 s for a renewal.

## Items

- [ ] 1. Renewal for one agent, with timing and backoff
- [ ] 2. The host process: start, lock, end, stop races
- [ ] 3. Failure status as data, CLI and agents list
- [ ] 4. Scheduled runs wait for fresh credentials
- [ ] 5. Docs, tests and e2e

## Out of scope

Alerts about failing renewal (#47). Custom and remote agents, which keep today's behaviour.

## Review and fixes

## Verification

## Follow-ups
