# 0044: Schedules, run records and transcripts for managed agents

- **PR:** #44 (branch `schedules`)
- **Status:** merged (2026-12-21)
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

Review of 2026-12-21 (PR comment). Each fix has a regression test.

1. **Linked `transcripts` folder followed by readers and delete.** New package `internal/safefs`: every host access to the agent folder goes through one `Dir`, which refuses a linked folder, works through an `os.Root` (no link can lead out), and is used by the transcript store and by the control files. Tests: `TestLinkedTranscriptsFolderIsRefused`, `TestRefusesLinkedFolders`.
2. **Huge file or FIFO freezes the host.** Files are opened `O_NOFOLLOW|O_NONBLOCK` (Windows: handle check), the open handle is fstat'ed for a regular file, and reads are capped (meta 64 KB, control files 4 KB, a transcript 8 MB with a "cut" note event, at most 200000 directory entries). Same for `readMeta`, `ReadLastStart` and `readSmall`. Tests: `TestHostileTranscriptFiles`, `TestReadFileIsBoundedAndPlain`, `TestControlFilesInHostileFolder`.
3. **Last start in the future stalls the schedule.** `Next` and the scheduler treat it as now (and the file is rewritten): the next run is at most one interval away. Tests: `TestNextEveryIgnoresFutureLast`, `TestFutureLastStartIsNotBelieved`.
4. **Chat messages lost on stop.** (Replaced in round 2, see N2.)
5. **chmod by path after the rename.** `safefs.WriteFile` sets the mode on the temp file's open handle before the rename; nothing chmods by path. Tests: `TestWriteFileModeBeforeRename`, `TestControlFilesInHostileFolder`.
6. **Queued tick after pause or `--off`.** `runScheduled` checks the schedule again: off drops any queued run, paused drops a timer run (run now still runs). Run now moves the next tick to one interval after it (documented). Test: `TestQueuedTickRechecksSchedule`.
7. **Skipped manual run recorded as timer.** `Recorder.Skipped(trigger, summary)`. Tests: `TestSkippedKeepsTrigger`, `TestManualSkipRecordsTrigger`.
8. **Wall clock.** The scheduler works out the next run again from the wall clock every 30 s (`Options.Recheck`) and re-arms when it differs or is overdue. Test: `TestWallClockJumpRearms`.
9. **Redaction gaps.** Literals are also matched in their JSON-escaped form; JSON tool input (claude, codex, byok) is decoded, redacted and re-encoded; `scheme://user:password@host` is a pattern, and env values containing such URLs (DATABASE_URL and the like) are redacted whatever the variable is called; event ids are redacted too. Test: `TestRedactJSONAndURLs`.
10. **Recording every session.** Kept as the owner wants (the aim is that another agent can read any session). Disk use and deletion are documented; no per-run cap.
11, 12. **Docs:** the previous result and `schedule.json` can be forged by an agent that can write its folder, including the token cost of a forged `every: 1m` (Transcripts section, "not tamper-proof").

Also from the owner: at 120 columns with the AI panel open the agents list used to hide Schedule and Last run. A narrow list with any scheduled agent now drops Modules and Roles (and Activity, Runtime) and shows one compact Last run column (`2m ago · alert`, `—`, `paused`); a list with room keeps Schedule and Last run in full. Test: `TestNarrowListShowsCompactLastRun`; tuishots frames regenerated.

### Final check

- **Changing `--at` after today's run skipped today's run at the new time.** With 08:00 already run and `--at` changed to 18:00 at 09:00, the next run was tomorrow, because any stored occurrence on today's date suppressed the day. A stored occurrence now counts only when it is at the schedule's current time of day, which also covers a time zone change (`TestNextAfterChangedTime`).
- **A daily run could be lost.** Found by CI (`TestAtScheduleNotRepeatedAfterClockStepBack` failed on Linux). When the 30 s wall-clock check ran just as a time of day came due, before its timer was handled, it worked out the next time as tomorrow and dropped the due one. The check now runs what is due, up to 10 minutes late (`TestDueDailyRunNotLostToRecheck`, which fails without the fix).
- `TestRotateVsStop` failed once in CI. #44 does not change that path: `StopAgent` removes the credentials folder without the token lock, so a rotation at the same moment can leave a token file behind (already revoked). To be fixed in #45.

## Verification

Run on the final tree of this branch:

- `gofmt -l .` empty; `go vet ./...` clean with GOOS=linux, windows and darwin; `make lint`; `go run ./tools/codemap -check` up to date; `go run ./docs/gen docs/reference` regenerated.
- `go test -race ./...` (see the PR for the result).
- Unit tests: schedule validation and `Next` across midnight, month end, weekdays and DST (New York, spring forward and fall back); transcript store (partial, interrupted, caps, redaction, symlinks, id validation); supervisor with a fake clock (runs at start and each interval, previous result in the prompt, failed and unknown levels, no burst after downtime, no early run after restart, skip records, pause, run now, resume, invalid control file ignored); fresh runs leave the claude session, the codex thread and byok history alone; app and CLI commands; TUI runs, transcript, search and prev/next with control characters.
- Real-binary smoke test with a fake `claude` on PATH in a temp workspace: launch with `--every 1m`, `agent runs`, `agent transcript` (the AWS key in a command was redacted), `run-now`, `--pause` picked up by the running supervisor, `agent stop`.
- Not verified: a real claude or codex run, Docker agents (control-file mode 0644 and a container-owned transcripts folder are reasoned, not run), Windows and macOS runs of the tests (only `go vet` for them), a DST change on a real machine.

## Re-review fixes (round 2)

- **N1.** `schedule-state.json` also keeps `last_occurrence`, the scheduled time that last ran (timer runs of an `--at` schedule only, not run-now). `Schedule.NextAfter` skips a candidate on that local date, so a clock stepped back or the repeated autumn hour does not run it twice. An occurrence dated after today is ignored (finding 3). Tests: `TestAtNotRunTwiceSameDate` (step back, DST both ways, normal day, bogus future), `TestAtScheduleNotRepeatedAfterClockStepBack`.
- **N2/N4.** `chat-pending.json` is gone. The poll takes messages only while no turn runs; a batch in flight when a turn starts is held in memory. On stop with a held batch it is not run: the operator gets "(N messages not handled: the agent was stopped; send them again)" through `reply` (spool fallback), inside the stop wait. A leftover `chat-pending.json` is deleted at start without reading it. A hard kill can still lose a held batch. Tests: `TestHeldBatchIsReportedOnStop`, `TestPollWaitsWhileBusy`.
- **N3.** `RedactJSON` decodes with `UseNumber` and returns the original bytes when no string changed. Test: `TestRedactJSONKeepsNumbersAndBytes`.
- **N5.** After opening each folder, safefs compares it (`os.SameFile`) with the Lstat result. Test: `TestOpenedFolderMustMatchLstat`.
- **N6.** At start the supervisor removes stale `.tmp-<pid>-<seq>` files (older than 1 minute) in the agent folder and `transcripts/`, through safefs. Test: `TestRemoveStaleTemps`.
- **Windows CI.** Mode-bit assertions are skipped on Windows (no mode bits; the folder's ACL protects files, now stated in the docs). The hostile-transcript test opened the file with O_APPEND and ignored the Truncate error; it now opens without it, checks every error and extends to twice the read cap. The reader was correct.

## Follow-ups (for #45)

- `WriteCredentials` chmods by path.
- `agent.log` is opened by path.
