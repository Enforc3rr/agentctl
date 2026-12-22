# 0050: Keep running: managed agents come back after a crash or a reboot

- **PR:** #50 (branch `keep-running`)
- **Status:** merged (2026-12-22)
- **Area:** `internal/model`, `internal/app`, `internal/runtime`, `internal/agentrun`, `internal/cli`, `internal/tui`, `docs`

## Goal

A managed local or Docker agent should keep running. Today, after a crash or a reboot it stays stopped, because the provider key is handed over once and never kept on disk. "Keep running" is on by default for every managed agent, with a switch per agent. The agent comes back through the normal start path, so the key, credentials and command rules are issued fresh. The key is never written to disk to make Docker restart a container.

## Design

Parts, each one reviewable alone (see Items).

1. **The wish and the switch.**
   - The wish ("this machine should run this agent") is a machine-local file `.agentctl/keep/ID.json`: set by `agent start`, removed first thing by `agent stop`. It is local on purpose: the encrypted state is shared by every machine that uses the workspace, and a pid or container only exists on the machine that started it. The file records the host name and the boot id, and a machine that is not the one in the file never restarts the agent ("two machines sharing a workspace").
   - The switch is `ManagedSpec.NoRestart` (written `no_restart`), default off, so "on" is the zero value and nothing is stored for the common case. Writing it raises the state format to 7 only for a workspace where some agent has the switch off, because an older build would drop it and restart anyway (see `FormatVersion`).
2. **Who restarts.**
   - The per-agent host process of #46 no longer ends when the agent dies while the wish is on. It stays, and on each loop looks at the agent: dead and wished means a restart step. Alerts keep working in that time (the process that sends them is alive).
   - **A crash of the host process itself** is covered three ways: `EnsureRenewals` (serve, the TUI, `bind`, `refresh`) now also runs a restart step for a wished agent whose process and host are both gone; the reboot service below runs `agentctl keep-running watch`, which does the same every 30 s for every registered workspace; and the service itself is supervised by systemd or launchd.
   - **The reboot service** is one small unit that the user installs once: a systemd user unit with linger on Linux, a launchd agent on macOS, a scheduled task on Windows. `agentctl keep-running install` prints the exact files and commands, needs a yes, never runs `sudo` (if `loginctl enable-linger` is refused it prints the line to run by hand), and `agentctl keep-running uninstall` removes it with one command. The app function `RebootService*` is what the AI panel's setup step will call later.
3. **One restart step** (`internal/app/keep.go`, policy in `internal/keep`, pure and tested with a fake clock):
   - Under a per-agent `keep-ID.lock` (the same lock `agent start` and `agent stop` take), re-read the wish, check this machine is the owner and the switch is on, and start the agent with the normal `StartAgent` path, with a guard that re-checks the wish just before the sandbox starts and a check after it (a stop racing a restart wins, always).
   - The reason is "crash" or "server reboot" (boot id differs). A shutdown or a kill is a crash. No exit file and no "finished on purpose" state exist.
   - **Backoff** 10 s, 1 min, 5 min; after 3 failed tries in a row the agent is marked down, alerted once (#47, as a source of its own: once and once on recovery), and tried every 15 minutes. A start that stays up for 10 minutes resets the count. More than 12 automatic restarts in 24 hours also marks the agent down and stops, so a loop that dies every few minutes can never keep burning AI usage.
   - **Failures a retry cannot fix** are read from the start error and from the tail of the agent's log, and named in plain words: sign-in refused, provider key missing, usage limit, workspace key not available. These are not retried (a usage limit waits for the reset time it names, at most 6 hours, 1 hour when it names none); the agent page says what to do, and `agent start` clears the state.
   - **Scheduled agents do not run extra**: a restart is a normal start, and the supervisor's `schedule-state.json` (last start, #44) lives in the agent folder, which a start does not clear. A test restarts and checks the next run time is unchanged.
   - **Audit and list**: `agent.restart`, `agent.restart-failed`, `agent.down` and `agent.up` entries; the last 20 restarts are in the keep file and shown on the agent page and by `agentctl agent restarts NAME`.
4. **A workspace key not available at boot.** The watcher opens each registered workspace; if the identity cannot be read (a file on a drive that is not mounted yet, a key held only in `AGENTCTL_IDENTITY`) it writes into each wish file of that workspace "the workspace key is not available: ..., run `agentctl agent start NAME` after signing in" and tries again each round. `keep-running install` warns when the key is only in an environment variable.
5. **Surfaces.** `agent show` (Keep running and Restarts lines, `--json` field `keep`), `agent list` (down state), the TUI agent page (mockup: Keep running row, space toggles, Restarts list), `agentctl agent keep-running NAME [on|off]`, `agentctl agent restarts NAME`, `agentctl keep-running install|uninstall|status`, one line in `agent start` output when the reboot service is not set up.

## Items

- [x] 1. Model: the switch, state format 8 only when off
- [x] 2. Pure restart policy (`internal/keep`): backoff, healthy reset, daily cap, failure classes
- [x] 3. Wish file, owner check, exit marker, per-agent lock, stop and start integration
- [x] 4. The restart step and the host process staying alive; `EnsureRenewals` covers a lost host
- [x] 5. Alert source for "down", audit entries
- [x] 6. Reboot service: files, install, remove, status, watcher; fake systemctl, loginctl, launchctl
- [x] 7. CLI and TUI
- [x] 8. Docs, tests, reference

## Out of scope

Custom and remote agents (they have no supervisor; they keep today's behaviour). Wiring the reboot service into the AI panel's plan (a later PR; this PR adds the app function). Taking over from an old agent (#51).

## Deviations

- **The boot service is a long-lived watcher, not a one-shot.** `keep-running watch` runs every 30 s and the service manager restarts it, so a host process that died (with the agent) is also brought back. A one-shot at boot would not cover that.
- **No state field for the wish.** It is a machine-local file, not a field in the encrypted state, so a shared workspace cannot make another machine start the agent, and no state format change is needed for the common case. Cost: an agent started by an older build, or on a machine whose `.agentctl` was wiped, is not restarted until the next `agent start`.
- **Only the host process restarts.** Everything else (serve, TUI, bind, refresh, the watcher) only makes sure that process exists (`EnsureRenewal` now also spawns it for a dead agent that is wished), so there is one place that decides.
- **Windows and macOS start at login, not at boot.** Said in the plan the install prints. Windows uses `schtasks` and was not run anywhere; macOS `launchctl bootstrap` was run only against a fake.
- **The failure class is a signed hint from the supervisor** (`failure.json`, HMAC with a per-start key the host keeps and the agent's tools never get), only changes wait and words, never ends retries. No exit.json.

## Review and fixes

- After #48 merged: the format bump is 8 (7 is State.Claude). #48's sign-in failures ("no token is stored", "both stored, choose") are read as a key problem that a retry cannot fix. The first start may build the image: the restart runs in its own goroutine so the host's status does not go stale, the process is not cut short by its watchdog while a restart is in flight (up to 20 minutes), and a build in progress is never counted as a crash (only a returned error is a failed try).
- Found by the real-binary run: killing the host process and the agent together within the 10 minute healthy window counts as a failed try (shown as "it stopped again 29s after the restart"): intended.

- Independent review round: no class ends retries (hourly slow retry, 15 min for down), sliding 24 h cap, stop wins by generation number (checked after the lock, before and after the sandbox starts), delete clears first, a start whose final update fails stops its sandbox, Docker unreachable and paused are their own states, clock-safe waits, machine id plus workspace path, safer boot service (escaping, no links, refresh, active and moved status), stop waits at most 30 s and cancels a build.

## Verification

Final tree, after the rebase on main: `gofmt -l .` empty; `go vet ./...` clean for linux, windows and darwin; `make lint`; `go run ./tools/codemap -check` up to date; `go run ./docs/gen docs/reference` no change; `go test -race ./...` passed (exit 0).

Tests: policy (backoff, down once, recovery, daily cap, classes, usage reset, hostile wait); restart with a fake clock and a killed fake supervisor (wait, restart, reboot reason, stop never undone, stop racing a restart, switch off, other machine, signed and forged failure reports, benign log text, sliding cap, clock back, stop between check and start and after start, delete during restart, final update failure, changed credentials try at once, clone and copied workspace, paused and unreachable Docker (fake docker), failing starts become down and are audited, schedule memory kept, daily cap, host process restarts and hands over, host ends with the switch off, watcher without the workspace key); reboot service with fake systemctl, loginctl, launchctl and a `sudo` that must never be called; CLI (a yes is needed and nothing is written without it, the printed file is the written file); TUI page.

Real binary, once, in a temp workspace with a fake `claude` and fake `systemctl` and `loginctl`: start, kill -9 of the supervisor (back after 22 s, listed by `agent restarts`, audited), kill of both host and supervisor then `keep-running watch --once` (host and agent came back), install and uninstall of the service (the exact unit printed, only the fake tools ran), `agent stop` then a watcher round (stays stopped).

Texts: the classifier matches only the Claude Code phrases taken from its binary (2.1.35x), whole and case-insensitive, and only in an error of the CLI (the supervisor classifies an error, never a reply; tested with a reply that quotes "Please run /login").

Real Docker (own image `FROM alpine:3` with a fake `claude` shell script, a stored fake Anthropic key, the TLS listener on the docker bridge address, `--every 1h`, then removed by name). Start through the real binary, then:

| Case | List said | Back after | After |
|---|---|---|---|
| `docker kill` | `exited (restarting)`, then running | 25 s from the kill (21 s the restart took) | one container, one supervisor in it, one host process, new `control-token` (issued 10:47:00, the first one 10:46:08), key file consumed, audit `agent.start` + `agent.restart` |
| `docker kill -s KILL` (stands for an OOM kill) | `exited`, `exited (restarting)` | about 70 s: it was the second death inside 10 minutes, so the wait was 1 minute (backoff as designed); the first record reads "failed: it stopped again 33s after the restart" | same |
| `docker stop` by hand | `exited (restarting)` | 20 s | same (it counts as a crash, documented) |
| `docker rm -f` | `exited`, `exited (restarting)` | 18 s | a new container with the same name |
| `docker pause` / `unpause` | `paused`, page says "the container is paused and left alone" for 50 s, nothing restarted | after `unpause` it ran at once | found and fixed: the page kept "paused" after the unpause (the host did not write the cleared flag); `TestKeepUnpausedContainerShowsRunningAgain` |
| `agent stop` | `stopped` | stays stopped (40 s watched), no container, no host process | stop took 2.4 s |
| `agent delete` | agent gone from the list | not restarted | no container, no agent folder, no wish file |

A scheduled run was not repeated early: with `--every 1h` the fake claude was called once over four restarts; with `--every 1m` the runs were exactly 60 s apart across a kill (1797937326, 1797937386, 1797937446), each with the key and the cloud files present. A chat reply could not be checked: this server's firewall drops the container's connection to the bridge address (`i/o timeout` in the agent log), so the agent's own heartbeat and chat never worked here; restarts do not depend on it.

Real binary in tmux (`-L test-50`, 220x60, local agent, fake claude): the agent page with Keep running on and with it off (space), a `kill -9` of the supervisor (page: "the agent stopped or could not be started, next try at 11:04 (8s)", then running with the Restarts list: "crash back after 12s"), and with the `claude` program removed, 3 failed tries (11:07, 11:08, 11:13), then `DOWN (next try at 11:28:39)` in `agent show`, `exited (down: see agent show)` in the list, one chat alert "keeping the agent running failing" with the reason and one "works again" after `agent start`.

Gates on the final tree: see the PR (gofmt, vet for linux, windows and darwin, codemap, reference, `go test -race ./...`, `make e2e` with the new section 15).

Not verified: a real systemd, launchd or Windows task (fakes only; Windows `schtasks` never ran); a real reboot; a real Claude usage-limit or sign-in message (the phrases are the ones from the binary, but no real failing run); a real OOM kill; the container's chat path (firewall, see above).

## Follow-ups
