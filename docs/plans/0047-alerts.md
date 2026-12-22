# 0047: Alerts for scheduled agents

- **PR:** #47 (branch `alerts`)
- **Status:** merged (2026-12-22)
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
- `TestSettingsModuleFormAndCheck` was a test bug (it pressed `down` twice and assumed the row; alone, the registry has other modules). It now uses `cursorTo`.

### Review of 53a8687 (findings 1 to 13), fixed

The rule behind all of it: a real problem must never end up both unsent and invisible. Each of 1 to 9 has a regression test that fails without the fix (`internal/app/alerts_review_test.go`, `internal/transcript/cache_test.go`, `internal/cli/chat_test.go`, `internal/control/chat_test.go`, `internal/tui/alerts_test.go`).

1. **Throttle decides from what was delivered.** Each source (runs, renewal, watchdog) keeps what was observed and what was delivered; a message the limit holds back stays due and the current state goes out when the window has room, saying how late it is. A step into alert may use a reserve of 3 beyond 10 an hour. The muted notice says what is held back and when sending resumes.
2 and 3. **A set of handled run ids instead of a high-water cursor.** New means the record exists and its id is not in the set. Unhandled runs are decided oldest first, 25 per pass, each in its own order, so a failure among many ok runs is announced with its recovery. Ids of deleted runs are pruned; the set is capped at 2000 with a floor id below which runs count as handled. First use takes existing runs as handled except the latest finished one. Interrupted runs count as failed.
4. **The mark counts every warning, alert, failed and unknown run whatever the route.** The ack is a set of seen ids too.
5. **Webhook queue.** The newest state per webhook is kept (never the URL), retried with back-off for 24 hours, marked late, then given up. A failing webhook shows in the agents list (`!`), the strip, the agent page and Settings. A retry follows a failure, so a message can arrive twice if the webhook took it but its answer was lost (documented).
6. **Watchdog.** No completed run for longer than max(3 intervals, 30 min), or an `--at` time missed by more than 1 hour, raises one alert and follows the usual reminder and recovery rules; counted from the agent's start and the last wake of the machine (a gap of more than 3 minutes between passes).
7. **Cost.** The run list is cached by folder modification time and finished metas are read once (`transcript.Recent`, `IDs`); an unchanged folder costs one stat. A test with 5000 runs checks that a refresh lists nothing and reads no file, under 5 ms per agent (`BenchmarkRecentUnchanged5000`: about 80 microseconds).
8. **Alerts look different in chat.** The CLI says "agentctl alert for NAME", the TUI shows an "agentctl alert" header; an agent's own text that starts with `[alert]` gets a label in front and no alert kind.
9. **`agentctl chat` skips alerts when waiting for a reply** (they go to stderr).

### Re-review of 293b895, fixed

1. **Floor.** It is never later than the host time (less a 10 minute margin, so a run made just now is never under it; the review said "now", but a floor exactly at now would hide the run created a moment before the pass), at trimming and on every pass. Ids more than 10 minutes ahead never move it and live in a small set of their own (64); more unhandled ones than that are not looked at one by one and raise one alert. Tests: 2,100 future records then a real failure; a clock one hour and one week ahead for two days (2,880 runs) then corrected.
2. **Cache.** Relisted at least every 30 s, never trusted when taken within 2 s of the folder time; the alert pass lists fresh (`IDsFresh`).
3. **Watchdog and long runs.** A running run is a sign of life until it passes 1 h 15 min; a newer run does not reset a stuck one.
4. **Resume and schedule change.** The schedule (with its paused flag) is remembered; a change or resume counts from then. A weekdays-only `--at` agent over a weekend: the test passes without any change, so there was no defect to fix there.
5. **Webhooks.** Removed: queue, status, fingerprint and marks are gone (read paths filter at once, the host prunes). Replaced (same name, new URL, noticed by a truncated hash of the URL): failing status reset, the newest queued state is sent to the new URL at the next pass.
6. **Mark.** The host pass keeps monotone counters (warnings, alerts); an acknowledgement stores the totals it saw; the mark is the difference. Before the host has run, the list falls back to the newest 200 runs.
7. **CI flake found on the way.** `TestStartManagedChecksBeforeLaunch` read the fake supervisor's `env` file while it was still being written (a pre-existing race in the test helper, seen once on ubuntu CI); the fake now writes to a temp name and moves it.
8. **Nits.** The host file keeps a copy of the previous good save and is restored from it when damaged; a cached `interrupted` status is read again.

Nits (first review): `BlockedAddr` refuses Teredo (2001::/32) and the local-use NAT64 prefix (64:ff9b:1::/48); docs corrected (recovery goes to the route of the level it recovers from; a failed or held-back message is retried, with the exact limits). Screens: the strip shows only when at least 5 agents still fit; the Alerts column dashes were misaligned because remembered rows ignored a column that grew (the row cache key now includes the column widths, a bug that existed before this PR); the agent rules page is titled "Agents › NAME › Alerts" with the Agents tab active; "Defaults for scheduled agents".

### Third review (of 1e01ed3), fixed

An agent can write into its own run folder, so its records may be forged; they must never hide or delay a real failure.

1. **The Floor never passes a run that is not handled** (in progress, or waiting its turn), nor the last 10 minutes. Newer forged ids could push it past a run before it ended. A first fix remembered runs in progress in a list of 64; forged older runs could push the real one out of it, so the list was replaced by this rule. More than 64 runs in progress raise one alert.
2. **Only ids under the Floor are forgotten.** With more than 2,000 records in the last 10 minutes, newer ids were forgotten and looked at again on every pass, which delayed a real failure by about 20 minutes. The set may now grow, and is trimmed as soon as the Floor can move.
3. **Burst.** More than 10,000 records above the Floor raise one alert of their own. A pass handles 500 runs (was 25); messages keep their own limit.
4. **First pass.** A run in progress when the host first looks is not history: it is judged when it ends. A record that cannot be read is tried again for 10 minutes.
5. **A flaky test from #44.** `TestScheduledRuns` advanced its clock after a run's record said completed but before the supervisor was idle, so the tick was recorded as skipped. It now waits for idle (proved with an injected 50 ms delay).

## Verification

After the re-review fixes: gofmt, `go vet` on linux, windows and darwin, `make lint`, `codemap -check`, a full `go test -race ./...` and `make e2e` (14 sections) passed on the final code. Every fix of the re-review was checked by mutation: removing it makes its test fail (floor clamp, future set, fresh listing in the pass, running-run sign of life, resume, schedule change, webhook sync, host file copy, host counters, removed-webhook filter, cache age, cache quiet time, cached interrupted).

After the review fixes (the last code change was a gofmt of `internal/alerts/send.go`; the checks below ran after it): gofmt, `go vet` on linux, windows and darwin, `make lint`, `codemap -check`, a full `go test -race ./...` and `make e2e` (14 sections) all passed. Mutation checks: no reserve fails the reserve test; deciding once per pass instead of per run fails the many-ok-runs test; the row key without column widths fails the alignment test. The earlier results below are from before the review.

- gofmt clean; go vet on linux, windows, darwin; make lint; codemap -check; docs/gen reference regenerated.
- go test -race ./... passed (the one failure, a wrong expectation in internal/model for an unknown class, was fixed and that package rerun with -race). The tui package alone was run with -count=1 after the last TUI change.
- make e2e: all 14 sections passed (section 14 is new: fake loopback webhook, URL grep over output, audit and agentctl.yaml).
- tuishots frames rendered and read at 80, 120 and 160 columns.
- Not verified: a real Slack or Discord endpoint (by rule), a real run through a live claude or codex, and the TUI in a real terminal.

## Follow-ups
