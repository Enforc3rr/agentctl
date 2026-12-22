# 0046: Keep a running agent's cloud access fresh

- **PR:** #46 (branch `renewal`)
- **Status:** merged (2026-12-22)
- **Area:** `internal/app`, `internal/cli`, `internal/agentrun`, `internal/agentcmd`, `test/e2e.sh`, `docs/runtimes.md`, `docs/managed-agents.md`, `docs/modules/gcp.md`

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

## Design details (as built)

- **Process**: hidden `agentctl agent-creds AGENT_ID --run N --wait-lock 60s`, started by `StartAgent` (after the state says running) through the variable `app.SpawnRenewer` (tests replace it so the test binary is never run as agentctl). Detached with the existing `detach` (new session / no console), environment inherited plus `AGENTCTL_WORKSPACE`, log `.agentctl/renewal/ID.log`. Arguments: id and a random run number, no secrets. For every managed local or Docker agent, with roles or without.
- **Run marker instead of a pid kill**: `StartAgent` writes `.agentctl/renewal/ID.run` (random number) under the control lock, after the "already running" check. `wipeCredentials` (stop) and delete remove it in the same control-lock step that removes the credentials folder. The process writes credentials only inside `ControlTokens().Do` and only while the file still holds its number, so no file appears after a stop; a quick stop and start gives a new number, the old process ends on its next poll (2 s) and the new one waits for the per-agent lock (`renew-ID.lock`, held for the whole life). The process is never killed by agentctl. A watchdog in the command cancels the loop on a changed marker and exits the process after 20 s if a cloud call hangs.
- **Timing** (per role): every role is issued when the process starts (no cache of its own, and nothing is read back from the agent-writable folder); then at `control.RefreshAfter(ttl)` but never later than two thirds of the life (a 60 s token needs this) and never more often than every 30 s; no expiry means 30 min; capped to just after the role's binding end. Wall time is read with the monotonic reading stripped and looked at every 2 s, so a sleep makes a renewal fall due at once. Failure back-off 30 s doubling to 5 min, with jitter. Each role has its own back-off and its own last good answer. A round issues the due roles in parallel (each under a 2 minute limit by abandoning the call), merges them with the last answers of the others (`Issued.add`), and writes the whole under the control lock. A failed role keeps its old answer, so its files stay; one that never worked leaves the pruning and credentials.env alone (`Issued.Incomplete`).
- **Credentials folder**: `WriteCredentials` now also writes `credentials-expiry` (earliest expiry, RFC 3339, not for one-module issues) and prunes it like other control files. Scheduled runs (`runScheduled`) wait up to 30 s (`agentrun.CredWait`) when it is in the past, re-reading it every 0.5 s on the injected clock.
- **Restarting a dead process**: `EnsureRenewal(agent)` (idempotent; a lock per agent for callers, another held by the process for its whole life, and a stamp so a process spawned a moment ago is not spawned again) is called by start, `bind`, `refresh`, a tick of `serve` and of the TUI's built-in serve (rate limited to 20 s), and when the TUI opens. Without a live process the status is `stopped`, which is a failure.
- **Status as data**: `.agentctl/renewal/ID.json` (state `ok`, `failing`, `needs-signin`, `stopped`; a safe `message`, `failed_roles`, the redacted `error` detail, fix, since, last_ok, next, beat, pid), read by `App.Renewal`, which reports `stopped` when no process holds the lock and `failing` (stalled) when a live process has not reported for 3 minutes. Shown in `agent show` (text and `--json`), `agent list` (`running (needs sign-in)`; `--json` field `renewal`) and, for local agents, as category lines in agent.log (the agent can read that file; the cloud's text goes only to `.agentctl/renewal/ID.log`, redacted and capped at 256 KiB while running). The audit log gets `agent.renewal.failing` and `agent.renewal.recovered`, the only times renewal rewrites the encrypted state.
- **Auth hint** in `internal/agentcmd` no longer says renewal is not automatic.

## Deviations and choices where the brief left room

- **No pid kill** at all (the brief allows only a recorded, verified one); the run marker ends the process by itself.
- **The TUI shows no renewal state**; it only calls `EnsureRenewals` when it opens. Its list redraws constantly and `App.Renewal` takes a file lock per agent; a cached indicator is left for #48 (see Follow-ups).
- **`refresh` stays all or nothing** (it has no memory between runs to keep a failed role's files); the renewal process is per role.
- **"Needs sign-in"** is decided from the error text (sso, login, expired, invalid_grant, 401, unauthenticated), not by module code, since the host never switches on a module name.
- A failed spawn is a warning, not a failed start; `agent show` then says `NOT RUNNING`.
- The brief's "share the control lock from #45" is the `ControlTokens().Do` lock that `wipeCredentials` already uses.

## Items

- [x] 1. Renewal for one agent, with timing and backoff
- [x] 2. The host process: start, lock, end, stop races
- [x] 3. Failure status as data, CLI and agents list
- [x] 4. Scheduled runs wait for fresh credentials
- [x] 5. Docs, tests and e2e

## Out of scope

Alerts about failing renewal (#47). Custom and remote agents, which keep today's behaviour.

## Review and fixes

First self-review:

- Mutation check: with the run-number test in the write step disabled, `TestRenewalNeverWritesAfterStop` fails (the credentials folder is back after the stop), so it does test the race.
- The first draft of the supervisor wait test hung when no timer was armed (no wait); the helper now checks for completion first.
- Found while writing: `tryLockFile`'s doc comment says Windows always succeeds, but the Windows file does implement a real try-lock, so the per-agent lock works there too.

Review of the PR (no blockers; seven should-fix items and four nits), all done, each with a test that fails without the fix:

1. **One failing role stopped the healthy one.** `IssueCredentials` is now `issueOne` per role plus `Issued.add`; the process keeps each role's last good answer, schedule and back-off (`roleRenew`) and merges them, so a failing role keeps its old files and the others renew on time. `credentials-expiry` is the earliest expiry of the roles that are not failing, so a broken role adds no wait to scheduled runs (the supervisor also stops waiting when the file is removed). The status names the failed roles. Tests: `TestRenewalOneFailingRoleDoesNotStopTheOther`, `TestRenewalRoleThatNeverWorkedKeepsItsFilesAndIsLeftOutOfExpiry`. `refresh` was left all or nothing (no memory between runs).
2. **A role bound later was never renewed.** The process now lives for the whole life of every managed local or Docker agent, roles or not; its 30 s look at the state notices a changed binding set and issues at once. Tests: `TestRenewalStaysForAgentsWithoutRolesAndPicksUpNewBindings`, `TestStartSpawnsRenewalForAgentsWithoutRoles`.
3. **Nobody restarted a dead process.** `EnsureRenewal` (see Design details), called from start, bind, refresh, serve ticks, the TUI's built-in serve and TUI start; a missing process is `stopped`. The docs say what happens when it crashes and none of those runs. Tests: `TestEnsureRenewal`, `TestEnsureRenewalFromBindRefreshAndServe`.
4. **A hung cloud call stopped renewal while the status said ok.** Each role's attempt has a 2 minute limit (the call is abandoned in its goroutine, never written from; it is not asked again while it runs); a timeout is a failure with its own category. Five stuck calls end the process (it is then restarted); a live process whose status is 3 minutes old shows as failing. Tests: `TestRenewalHungAttemptIsAFailure`, `TestRenewalEndsWhenAttemptsPileUpHung`.
5. **A clock set back delayed renewal.** Every deadline remembers the interval it was armed with, and the time left is clamped to it on each look. Test: `TestRenewalClockSetBack` (forward steps: `TestRenewalAfterSleepRenewsOnceAtOnce`).
6. **The cloud's text reached agent.log.** agent.log gets a category and the fix; the detail goes to `.agentctl/renewal/ID.log` and the status file, redacted (values of the credentials in hand and of secret-looking variables of the process, control characters removed) and capped at 256 KiB while running; audit entries carry the category only. Tests: `TestRenewalFailsThenRecovers`, `TestRenewalDetailGoesToTheHostLogRedacted`, `TestRenewalHostLogIsCappedWhileRunning`.
7. **No test for the scheduler wiring.** `TestSchedulerHoldsRunForExpiredCredentials` fires a schedule with an expired `credentials-expiry` and checks that no turn starts until the file is rewritten or 30 s pass (checked: it fails with the `waitCredentials` call removed). The supervisor now takes the folder from `AGENTCTL_CREDENTIALS_DIR` itself (`Options.defaults`), and a case covers that. A Docker container path is the same variable; there is still no Docker renewal test.

Nits: the interval floor is 30 s (`TestWaitForFloorsTheInterval`); the process ends with a status after 10 minutes of unreadable state (`TestRenewalEndsWhenTheStateCannotBeRead`); the first renewal no longer reads the agent-writable expiry file (every role is issued at the start of the process); the docs now say a local agent runs as the operator and is not isolated from the renewal process. The "needs sign-in" word heuristic (nit 10) stays a heuristic, as written in the design.

Mutation checks of the new tests: the clamp, the bind call, the agent.log detail, the redaction and the end-on-no-roles change each make their test fail.

- `TestSchedulerHoldsRunForExpiredCredentials` failed once in CI (34.5 s instead of 30 to 32 s). The test advanced its fake clock whether or not the supervisor was waiting on it, so a slow runner inflated the measured wait. It now advances only when a timer is waiting. The code was right.

- **Rejected credentials looked like an empty list.** Found by accident: CI's machine has a real gcloud, a #45 test had `/usr/bin` in its PATH, and gcloud answered an invalid token with a warning, "Listed 0 items" and exit status 0. An agent would have reported that there are no VMs. `run_command` now treats a rejected or denied request on stderr as an error even at exit status 0 (`TestRunnerExitZeroWithRefusedRequestsIsAnError`). The test no longer finds the real gcloud.

## Verification

- Unit tests (fake module, injected clock, `SpawnRenewer` replaced): renews at two thirds of life and never rewrites state.age or audits working renewals; failing then recovering (one audit entry each, back-off bounded, agent.log lines, needs-sign-in status); a stop in the middle of a renewal leaves no folder; stop then start quickly (old process ends, new one takes over); two processes for one run (second gives up); unbound role's file removed at the next renewal; ends with no roles or a deleted agent; renewal at once after a simulated sleep; no-expiry and binding-end timing; spawn only for managed agents with roles and a refused second start does not touch the run; spawn argv has no secrets; status for display. Supervisor wait for renewed credentials (waits, gives up after 30 s, ignores bad files); CLI hidden command, `renewal` JSON field, text rendering.
- After the review fixes: `go test -race ./...` passed (exit 0) and `make e2e` passed (section 13 included) after the last code change;
- Before them: `go test -race ./...` passed after the last code change; `gofmt -l .` empty; `go vet ./...` for linux, windows, darwin; `make lint`; `go run ./tools/codemap -check`; `go run ./docs/gen docs/reference` (no change: the command is hidden).
- `make e2e` passed, new section 13 included: real binary, fakecloud GCP with a 60 s token, managed byok agent on the fake LLM, token file renewed by itself within 90 s, process args free of the key, stop ended the process and wiped the folder. Docker sections ran as far as this machine allows (the container could not reach the host: existing SKIP).
- Not verified: Windows and macOS live runs (CI only compiles and unit-tests them); a real SSO expiry; a real gcloud; a Docker agent renewing (the Docker path reuses the same code but has no test of its own here); the TUI (unchanged).

## Follow-ups

From the second review, to be done in #47, which extends the same process:

- `EnsureRenewal` should re-read the runtime status inside its lock, and skip an agent whose status call fails (Docker daemon down), so a stale "running" cannot respawn a process every 20 s.
- The limit on hung calls counts one per role, so an agent with fewer than five roles never reaches it and is not restarted.
- A process that exits because the state is unreadable is restarted every 20 s without backoff.

- Show the renewal state in the TUI agents list and detail (needs a cached read, not a file lock per redraw); #47 turns the status data into alerts.
- Let `refresh` keep a failed role's files too (it would need the last answers kept somewhere).
- A Docker agent's container log does not carry the renewal lines (agent.log is local only); `agent show` and `.agentctl/renewal/ID.log` do.
