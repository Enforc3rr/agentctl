# 0047: Alerts for scheduled agents

- **PR:** #47 (branch `alerts`)
- **Status:** ready for review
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

- [x] 0. Follow-ups from #46
- [x] 1. Routing and repeat rules (pure function), config and state
- [x] 2. Webhook store and sender
- [x] 3. Watching runs and sending from the host process, chat and mark
- [x] 4. CLI
- [x] 5. TUI: marks, renewal status, Settings › Alerts, agent rules
- [x] 6. Docs, tests and e2e

## Design details

- **Where it lives.** Rules and webhook names/kinds are in the encrypted state (`State.Alerts`, `ManagedSpec.Alerts`), not agentctl.yaml; the state format is 6 only when alerts are used. URLs are the secrets `webhook/NAME`, hidden from `secret list/set/remove` and from the assistant context.
- **Pure core.** `alerts.Decide` (change, remind, recover) and `alerts.Throttle` (10 per hour, then one muted notice) have no I/O; `Event.Payload` escapes per kind; `Sender` checks the address at dial time.
- **Host pass.** `internal/app/alerthost.go`: reads new run records with `transcript.ListRange` (hostile folder, via safefs), saves the cursor and tracks before sending (at most once), ignores ids from the future and, with no memory, runs older than 10 minutes. It runs from the renewal process in a goroutine.
- **Chat.** `chat.alert` operator request when serve is up, a direct append under the chat lock when it is down, else a queue in the host file. Messages carry `Kind: alert` and start with `[alert]`.
- **Mark.** Runs that went to chat since the ack file; cleared by opening Runs, `m`, or `agent alerts --ack`.
- **Follow-ups from #46 (item 0).** `EnsureRenewal` re-reads the status inside its lock; a role that stays hung ends the process after 5 rounds; a crashing renewal process backs off 30 s up to 10 min (a record in `.agentctl/renewal/ID.crash`, cleared after 5 healthy minutes).

## Deviations and choices

- Defaults and webhooks are in the encrypted state, not agentctl.yaml (a webhook name reveals little, but the defaults travel with the secrets and the format guard protects older builds).
- The TUI picks one webhook per level (`←/→`); the CLI takes several.
- The recovery message goes to the route of the level it recovers from.
- A renewal failure alerts once as `alert` and once on recovery (no reminders).
- An alert in a chat can be taken for the reply by a script waiting in `agentctl chat` (documented in chat.md).
- The AI-panel part of mockup 20 is #48 and not built.
- A run that ends as the agent stops is handled at the next start.

## Out of scope

Desktop notifications and email. Setting alerts from the AI panel (#48).

## Review and fixes

- Test arithmetic fixed twice (reminders at 24 h steps; recovery goes to the old level's webhook).
- The first CLI test used real DNS and sleeps; now loopback with `--allow-private` and a no-op sleep.
- A narrow list lost the Alerts column; the mark is now `● N`, and the renewal words go under the list.
- Help rows for alerts moved to their own section (a guard test keeps the built-in help text).
- `TestSettingsModuleFormAndCheck` fails when run alone on the base commit too (it passes in the full package run); not caused by this PR.

## Verification

- gofmt clean; go vet on linux, windows, darwin; make lint; codemap -check; docs/gen reference regenerated.
- go test -race ./... passed (the one failure, a wrong expectation in internal/model for an unknown class, was fixed and that package rerun with -race). The tui package alone was run with -count=1 after the last TUI change.
- make e2e: all 14 sections passed (section 14 is new: fake loopback webhook, URL grep over output, audit and agentctl.yaml).
- tuishots frames rendered and read at 80, 120 and 160 columns.
- Not verified: a real Slack or Discord endpoint (by rule), a real run through a live claude or codex, and the TUI in a real terminal.

## Follow-ups
