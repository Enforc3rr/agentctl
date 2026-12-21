# 0044: Schedules, run records and transcripts for managed agents

- **PR:** #44 (branch `schedules`)
- **Status:** in progress
- **Area:** `internal/model`, `internal/agentrun`, `internal/app`, `internal/cli`, `internal/tui`, `docs/managed-agents.md`

## Goal

A managed agent can repeat its task on a schedule, and every session it runs leaves a full transcript that a person, and later another agent, can read. This is the base for serving requests such as "check my VMs every 5 minutes" from the AI panel (#45 to #47).

## Design

- **Schedule** on the managed spec: either an interval (`every`, 1 minute to 7 days) or a local time (`at` HH:MM, optional weekdays), a session mode (`fresh`, the default, or `same`) and `paused`. It raises the state version only for workspaces that use it, because an older build would drop it.
- **The supervisor runs it**, so it continues after the TUI closes. An interval schedule runs at start and then every interval. Turns never overlap: a tick that falls during a run is recorded as skipped, and missed ticks (sleep, downtime) are not replayed. Scheduled runs do not need `agentctl serve`.
- **A fresh run** never touches the session used for chat. Its prompt is the task, the previous result (capped, marked as data and not instructions), and a request to end with `LEVEL: ok`, `LEVEL: warning` or `LEVEL: alert`. A failed run is recorded as `failed`; a missing level as `unknown`, never as ok.
- **Transcripts**: every turn (first task, chat, scheduled) is recorded as it happens in the agent's local folder (files 0600), as one JSON-lines format for all kinds: prompt, text, tool call, tool result, reply, error. Keys the agent was given and common token formats are removed before writing. Large tool results are cut with a note. Nothing is pruned automatically.
- Scheduled replies are not posted to chat here; #46 decides what reaches the operator.

## Items

- [ ] 1. Schedule in the model: validation, next-run calculation, state version
- [ ] 2. Supervisor: scheduled runs, skip, pause, run now
- [ ] 3. Transcripts for claude-code, codex and byok, with redaction
- [ ] 4. CLI: schedule flags, runs, transcript, run now, delete
- [ ] 5. TUI: list columns, Runs tab, transcript viewer
- [ ] 6. Docs and tests

## Out of scope

Module command sets (#45), alerts and webhooks (#46), transcript readers and the AI panel (#47).

## Review and fixes

## Verification

## Follow-ups
