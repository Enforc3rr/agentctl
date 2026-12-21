# 0044: Schedules, run records and transcripts for managed agents

- **PR:** #44 (branch `schedules`)
- **Status:** ready for review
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

- [x] 1. Schedule in the model: validation, next-run calculation, state version
- [x] 2. Supervisor: scheduled runs, skip, pause, run now
- [x] 3. Transcripts for claude-code, codex and byok, with redaction
- [x] 4. CLI: schedule flags, runs, transcript, run now, delete
- [x] 5. TUI: list columns, Runs tab, transcript viewer
- [x] 6. Docs and tests

## Out of scope

Module command sets (#45), alerts and webhooks (#46), transcript readers and the AI panel (#47).

## Decisions and deviations

- **One meta file per run, not one shared index.** `transcripts/<id>.meta.json` beside `<id>.jsonl` is the index entry. A shared index would be appended by the supervisor (maybe in a container) and rewritten by `agent runs --delete` from the CLI with no portable lock; separate files cannot race. Ids are `YYYYMMDDTHHMMSSZ-<ms hex><3 random hex>`, sorted by time, and validated with a strict pattern before any path is built.
- **Live control through files** in the agent folder: `schedule.json` (new schedule, or `null` for off), `run-now`, and the supervisor's own `schedule-state.json` (last start). Polled every second, size-capped, symlinks refused, unknown fields and invalid schedules ignored with a log line. `agent start` deletes `schedule.json` and `run-now` so the encrypted state stays the truth. Files are mode 0644 for docker agents (the container user is not the writer), 0600 otherwise.
- **Turns are owned by one goroutine; the chat long poll and the scheduler run in their own goroutines.** A tick while a turn runs is recorded as `skipped` once; a run-now during a turn is also recorded as skipped (not queued). Overdue schedules (restart after downtime) run once, never in a burst. With a schedule the first-task marker is set at start, so `--off` later cannot make the one-time task run.
- **Spool**: replies kept while serve is down are now guarded by a mutex, because the poll and turn goroutines both touch it.
- **Tokens** are input + output + cache creation for claude, input + output for codex, none for byok (the provider parsers do not read usage).
- **Codex events are unverified**: written from the docs, not checked against an installed codex. Unknown events and item types become one note per run, never an error.
- **Redaction** covers the literals given (provider key, control token, values of env vars whose names contain KEY, SECRET, TOKEN, PASSWORD, ...) and patterns (AWS keys, GitHub tokens, `ya29.`, `sk-`, PEM, long bearer tokens). A secret with no such form is not removed. The viewer footer says "Keys given to this agent and common token formats are removed", as briefed.
- **TUI**: the Runs and transcript screens are separate screens opened with `t` (list or detail), not a tab inside the detail screen: the detail screen's tabs are module filters. The Overview/Chat/Roles tab strip of mockup 22 and all Alerts parts (#46) are left out. Schedule and Last run columns need 100+ columns of list width, so they show in the stacked layout, not next to a 50% AI panel.
- **State format 4** only for workspaces with a schedule (`StateVersion` is 4; plain managed agents stay at 3, others at 2).
- `agent run-now` requires a schedule and a running agent. It is not added to the assistant allowlist (nor are schedule, runs, transcript).

## Review and fixes

## Verification

Run on the final tree of this branch:

- `gofmt -l .` empty; `go vet ./...` clean with GOOS=linux, windows and darwin; `make lint`; `go run ./tools/codemap -check` up to date; `go run ./docs/gen docs/reference` regenerated.
- `go test -race ./...` (see the PR for the result).
- Unit tests: schedule validation and `Next` across midnight, month end, weekdays and DST (New York, spring forward and fall back); transcript store (partial, interrupted, caps, redaction, symlinks, id validation); supervisor with a fake clock (runs at start and each interval, previous result in the prompt, failed and unknown levels, no burst after downtime, no early run after restart, skip records, pause, run now, resume, invalid control file ignored); fresh runs leave the claude session, the codex thread and byok history alone; app and CLI commands; TUI runs, transcript, search and prev/next with control characters.
- Real-binary smoke test with a fake `claude` on PATH in a temp workspace: launch with `--every 1m`, `agent runs`, `agent transcript` (the AWS key in a command was redacted), `run-now`, `--pause` picked up by the running supervisor, `agent stop`.
- Not verified: a real claude or codex run, Docker agents (control-file mode 0644 and a container-owned transcripts folder are reasoned, not run), Windows and macOS runs of the tests (only `go vet` for them), a DST change on a real machine.

## Follow-ups
