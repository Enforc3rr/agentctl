# 0047: Alerts for scheduled agents

- **PR:** #47 (branch `alerts`)
- **Status:** in progress
- **Area:** `internal/model`, `internal/app`, `internal/cli`, `internal/tui`, `docs/alerts.md`

## Goal

A scheduled agent ends each run with a level (#44), but nobody is told. Alerts must be configurable: which level reaches which channel, per agent, with defaults in Settings. Channels: chat with a mark in the agents list, and webhooks (Slack, Discord, any URL).

## Design

- **Levels and defaults**: ok goes to the transcript only; warning and alert go to chat and the mark; a failed run counts as alert and a run without a level as warning, so a broken monitor never looks healthy. Failing credential renewal (#46) alerts too.
- **No repeats every few minutes**: a message when the level changes, a reminder while it persists (every 6 hours by default, per agent), and one message on recovery.
- **The host sends, not the agent.** The per-agent host process from #46 watches the run records, so alerts work with the TUI and serve closed, and the agent never sees a webhook URL. Run records are hostile input: rate limit, escaped markup and mentions, 500 characters at most, no choice of destination.
- **A webhook URL is a credential**: stored as an encrypted secret, never shown again, logged or put in an error. https only, no redirects, private addresses refused unless allowed.
- **Limit**: the agent judges its own level. A wrong judgement can still miss a problem.

## Items

- [ ] 0. Follow-ups from #46
- [ ] 1. Routing and repeat rules (pure function), config and state
- [ ] 2. Webhook store and sender
- [ ] 3. Watching runs and sending from the host process, chat and mark
- [ ] 4. CLI
- [ ] 5. TUI: marks, renewal status, Settings › Alerts, agent rules
- [ ] 6. Docs, tests and e2e

## Out of scope

Desktop notifications and email. Setting alerts from the AI panel (#48).

## Review and fixes

## Verification

## Follow-ups
