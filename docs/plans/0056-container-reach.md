# 0056: Tell the owner when containers cannot reach agentctl

- **PR:** #56 (branch `container-reach`)
- **Status:** merged (2026-12-22)
- **Area:** `internal/app` (reach.go, planner_setup.go, doctor.go, app.go), `internal/tui/aiplan_setup.go`

## Goal

A host firewall (ufw on Ubuntu, firewalld) drops container-to-host traffic: the docker agent starts, but its chat is dead and nobody is told.

## Design (as coded so far, untested)

`CheckReach` (reach.go) runs a throwaway container from the agent image with curl and a mounted CA, 5 s limit, and treats a verified TLS handshake as proof of our serve. If it fails while the host reaches serve, it is a firewall: plain-words problem, the exact `sudo ufw allow in on docker0 to any port PORT proto tcp` (firewalld: a `sh -c` pair), interface and port named. New setup step `reach` in the AI panel plan; fix card: enter runs it, `r` checks again, `c` continues without chat (`Edit no_chat`). `agent start` prints one warning line (cached 10 min, never blocks). `agentctl doctor` has a "container reach" row.

## Items

- [x] 1. `CheckReach` (reach.go): throwaway container, curl, CA mounted, 5 s, the verdict from curl's exit code; cached per address and image for 10 minutes; `ReachBlocked` only when the host itself reaches serve.
- [x] 2. Setup step `reach` in the AI panel plan; fix card with the command, `r`, `c` (`Edit no_chat`); footer hints.
- [x] 3. `agent start` warning line (not for restarts, never blocking); `agentctl doctor` row `container reach`.
- [x] 4. `no contact`: `control.Activity.NoContact`, in `App.Activity`, shown in the list cell, `agent show`, the agent page.
- [x] 5. Tests that assumed a free port: grep found one (`TestAnotherProgramOnThePortIsNamedAsSuch`, fixed in #55); the rest are literal strings or skip when the port is held.
- [x] 6. Docs (`docs/managed-agents.md`).

## Review of #56 (2026-12-22): changes

- `agent start` never waits: it prints from a kept result only; the check runs in the agent's host process (renewal process) in the background and is kept in `<workspace>/.agentctl/reach.json`, which list, show and the page read. Not on scheduled runs.
- Three answers; blocked only when the container ran, curl said timeout (28) or refusal (7), the listener is bound to an address the bridge reaches, and the host reaches our serve. Docker errors (125), a missing image, no curl, name (6) and TLS (35, 51, 58, 59, 60, 77) errors and loopback or foreign listeners have their own sentence (`ReachProblem`) or are `unknown`, never a firewall command.
- Unknown is kept 2 minutes, doubling per repeat up to 10.
- Undo commands next to the fix and in the docs; interface name checked (`^[A-Za-z0-9_.-]{1,15}$`, else no command); covers the default bridge network only (the one agents run on); rootless Docker, Docker Desktop and Podman get no firewall command.
- Tests: the three review tests (renamed), exit-code mapping against a fake docker script, start-path test (a probe that never returns, start still returns, no probe ran), file sharing, undo/iface, flavor.

## Re-check of #56: changes

- `reach.json` holds only the outcome, a cause code, time, fail count, listen address and port (an agent on the host can edit the file). Command, Problem, Iface and Skip are never written or read back; a reader refuses unknown states and causes, future or older than an hour timestamps, fail counts outside 0..20, and a listen or port that is not the live `control.listen`. Words are rebuilt in the reading process (`reachFromRec`); a start, list, show or page says to run `agentctl doctor` for the command, because the real command needs Docker (bridge name). The doctor and the AI panel run the check themselves and keep the full text in memory.
- "Blocked" is kept 1 minute; a heartbeat of a Docker agent (`Server.OnHeartbeat` in `serve` and the built-in serve) clears it in memory and in the file.
- The file is written under `LocalLock("reach.lock")` (the workspace's existing cross-process lock).
- Gates: vet three OS, codemap clean; `go test -race` on app, cli, tui, control with claude off PATH passed except `TestAnotherProgramOnThePortIsNamedAsSuch`, where an earlier rebase had put back the hard-coded port 7443 that main had already fixed (another builder holds 7443 here); restored main's version and it passes; `make e2e` all 15 sections. The full app package was not run a second time after that one-test fix.
- Tests: planted command, tampered fields (state, cause, fails, timestamps, port, listen), clock-in clears (docker yes, local no), blocked TTL, start warning makes no Docker call.

## Verification

- Unit tests: `reach_test.go` (ok and cache, blocked with ufw, firewalld and no tool, no serve, other program, no curl, no listener, the plan stops on a firewall and goes on after the fix or `no_chat`, `no contact` with and without a heartbeat and with the firewall named); TUI test for the fix card and `c`. Existing planner tests now expect the extra `reach` step.
- Real, on this server (its firewall really drops container to host traffic; I did not change it): my own image (alpine, curl, a fake claude), a wrapper over docker that only answers `build` by tagging that image, the AI panel in tmux (`-L test-56`, 220x60) with a fake `claude` as the AI. Review listed step 3. Create stopped at it with the card ("This machine's firewall blocks containers..."; no firewall tool is installed here so it gave the generic text and the port 7443 and docker0 it names). `c` created the agent. `agent start` printed the one warning line (7.9 s the first time, the check is cached after). `agentctl doctor` printed `container reach` as a warning with the fix. After 90 s the list said `no contact` and the page said why. The working case is covered with fakes only (no firewall to open here).
- #55's install path, fake `systemctl`, `loginctl` and a `sudo` that records a call, first on PATH, temp HOME, binary of this tree: `keep-running install` printed the unit (with the new launcher) and ran only the fake tools; `status` said installed, active, the program path, one workspace; `uninstall` removed the unit and kept `keep-running.json`; `install` again kept the list; with the binary moved `status` said the program was gone. Sudo calls: 0.
- Not verified: ufw and firewalld commands on a machine that has them (the text is tested, the commands never ran); Docker Desktop.

- Real, again after the review fixes (own alpine+curl image, own serve on the docker bridge address, firewall untouched): `agentctl doctor` warned with the generic text (no firewall tool here, so no command); `agent start` with a result kept printed the warning in 1.2 s; with no result kept it printed nothing, returned in 1.4 s, and the agent's host process then wrote `.agentctl/reach.json` (blocked, docker0); `agent list` showed `no contact` and `agent show` named the firewall, from another process.
- Gates on the final tree (rebased on #52, d03eff5; run with the folder holding claude off PATH): `go test ./internal/tui ./internal/app ./internal/cli` found one failure in my tui test (the skip line was cut by the new pane, now wrapped), fixed; `go test -race ./...` then passed except `TestRecentReadsNothingWhenTheFolderDidNotChange` (internal/transcript, speed test, code untouched) at load 8, which passes alone under -race; `make e2e` all 15 sections; vet linux, windows and darwin clean. Older text follows.
- Gates before the review: gofmt, vet (linux, windows, darwin), codemap, reference docs clean; `make e2e` all 15 sections pass; `go test -race ./...` passes except the `TestRenewal*` tests, which are real-time and failed in the first race run and in one plain group run while the box had load 8 to 10 (rounds 3, want 5); they pass alone and in a plain group re-run (17 and 21 tests ok), and pass on main. The first race run also found 4 tests that started a real check container; fixed by a default test probe (`reach_default_test.go`).

## Follow-ups

None: the result is a file now, so `agent show` names the cause from any process.
