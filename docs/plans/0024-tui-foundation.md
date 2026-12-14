# 0024: TUI foundation: screen registry, first-run wizard, built-in serve

- **PR:** #24 (branch `tui-foundation`)
- **Status:** merged (2026-12-14)
- **Area:** `internal/tui`, `internal/app` (new `serve.go`), `internal/workspace` (config), `internal/cli` (root, serve, config), `docs/tui.md`, `docs/for-agents.md`

## Goal

The maintainer asked: "Why is agentctl not a TUI? Currently I have to manually configure everything on my own." Today `agentctl` outside a workspace prints "run `agentctl init`" and exits, and chat and heartbeats need a second terminal running `agentctl serve`. This PR is the foundation for making the TUI the front door: a screen registry so later PRs (#25 settings and launch, #26 remaining CLI features, #27 AI setup assistant) add screens without editing `tui.go`; a first-run wizard; and a built-in `serve` that lives inside the TUI process.

## Design

**Registry.** `screen` becomes a string id. A `Screen` interface (`internal/tui/registry.go`) has `ID`, `Title` (crumb), `Init` (called when opened), `Update` (keys), `View` (body and footer), `Keys` (global keys that open it, and from which screen) and `Help` (rows for the `?` view). Optional interfaces: `Typer` (a text input has focus, so letters are text) and `MsgHandler` (the screen owns some `tea.Msg` types). Each screen file calls `register()` from `init()`. `tui.go` only dispatches. Per-screen state for new screens lives in `Model.screenState` (`stateOf`), so no field is added to `Model`. Existing screens keep their typed state fields (no behaviour change). Help sections are ordered by a `HelpOrder`, text is unchanged.

**Wizard.** `tui.RunSetup(openErr)` runs when `cli` cannot open a workspace and stdin/stdout are terminals. Screen `welcome` (file `wizard.go`): intro, then a form (name, folder, runtime default, Docker image if docker), then create. It calls `workspace.EnsureIdentity` and `workspace.Init` (what `agentctl init` calls), shows the identity path with a back-up warning, then the `checklist` screen. The checklist is data-driven: `registerChecklist(item)`, items with no registered target screen show "coming soon". When the workspace exists but the identity is missing the wizard offers to create one and shows the public key to send. When the identity cannot decrypt (`age.NoIdentityMatchError`), the `notmember` screen explains and shows the key and the `agentctl team add` command. The non-TTY CLI path is unchanged.

**Built-in serve.** `app.StartBuiltinServe` (new `internal/app/serve.go`) is the logic of `agentctl serve` as a library call: lock (`ServeLock`), socket, optional TLS listener from `control.json` (`LiveControl`), operator token, chat, silence check. It never writes to stderr (log lines go to a callback). `app.ServeState` reports builtin / running (pid from `.agentctl/serve.pid`, written by `ServeLock`) / off, by trying the lock the same way serve does and dialling the socket. Config key `tui.serve` = `auto` (default) | `off` | `background`. On quit with running agents the TUI asks (stop, or keep running); `background` skips the question. Keep-running is `app.HandOver`: start a detached `agentctl serve --wait-lock 15s` (own session, log in `.agentctl/serve.log`) first, check it did not die at once, then stop the in-process server. The detached process retries the lock until the in-process one releases it, so there is no gap beyond the socket rebind. The in-process server deletes its operator token before releasing the lock (the successor writes its own after).

**No screen corruption.** While the TUI runs, `os.Stderr` and the `log` package are redirected to `.agentctl/tui.log` (or the null device without a workspace), and restored on exit. This catches `app` code that writes warnings to stderr directly.

## Items

- [x] 0. This plan.
- [x] 1. Screen registry; migrate agents, detail, roles, catalogue, audit, who, chat pane.
- [x] 2. `docs/for-agents.md` recipe.
- [x] 3. Wizard, checklist, not-a-member screens; `RunSetup`; cli wiring.
- [x] 4. `app.StartBuiltinServe`, `ServeState`, `HandOver`; `serve --wait-lock`; `tui.serve` config.
- [x] 5. Serve status line, quit prompt, stderr capture.
- [x] 6. Tests, docs/tui.md, `make codemap`.
- [x] 7. tmux walkthrough, verification.

## Out of scope

Settings and launch screens (#25), remaining CLI features in the TUI (#26), AI setup assistant (#27). Phase 3 work in `internal/control`, `internal/runtime`, `internal/agentrun` is untouched.

## Review and fixes

Review of the pushed PR (and the rebase onto main with #23) found:

1. **Blocker: keep-running failed when `control.listen` is set.** `serve` bound the TLS port before it took the lock, so the detached `serve --wait-lock` hit "address already in use" while the built-in server still held the port, and exited at once. Fix: `app.HoldServeLock` (used by `serve` and the built-in server) takes the lock first, with `--wait-lock` waiting, and only then binds the socket and the port. `HandOver` stops the built-in server only after the successor survived its first 300 ms, then waits until the successor's socket (and the TCP port) answer and says clearly if it never does. Tested with `control.listen` on a free port.
2. A second TUI never took over serve: the status tick now starts the built-in serve when nothing runs (policy auto or background).
3. No built-in serve in a workspace the identity cannot read (`StartBuiltinServe` loads the state first, like `serve`; the tick skips the start on the not-a-member screen).
4. `ServeState` no longer takes `serve.lock`; it dials the socket. The pid file holds `pid starttime`; the pid is shown only if alive and the start time matches (Linux; elsewhere liveness only), so a stale or reused pid is never shown or killed.
5. `runModel` defers the stderr restore and the serve stop (panic safe). Descriptor 2 itself is redirected (`dup3`/`dup2`; `SetStdHandle` on Windows), so runtime panics and children cannot paint the screen; the wizard switches to `tui.log` once the workspace exists.
6. Windows: `tryLockFile` is now a real `LockFileEx` lock (dropped by the system when the process dies, so no stale lock), so the lock and `--wait-lock` protect there too.
7. Nits: typed `workspace.ErrNoIdentity` instead of string compares; `~` expands in the wizard folder; the identity is created only after `workspace.CheckInit` passes; `quit(force)` honours force (ctrl+c quits without the question); the serve status is kept on narrow terminals (the rest is cut first); the handover test tolerates a 500 ms gap (measured 14-30 ms).
8. #23's `e` enrol modal moved into `internal/tui/enroll.go`; its key stays in the agents and detail key handlers, with a help row on the agents screen. The built-in serve also sets `JoinCheck` and `JoinAudit` like `serve`.

**TestRotateVsStop ("a stopped agent kept a hash").** It failed twice in my first full-suite runs. I could not reproduce it: 3 full `go test -race ./...` runs, 3 runs of `./internal/...` with `GOMAXPROCS=2` and six CPU hogs, 8 runs of the `internal/app` package under hogs, and 240 rotate-versus-stop rounds under hogs all passed. Reading `RotateToken`, `StopAgent` and `Tokens.Do` shows no interleaving that leaves a hash (Rotate only edits an existing entry and everything runs under `control.lock`), so the only way the entry survives is `Remove` not running: `StopAgent` returning early with an error, or `revokeControl` failing. The test discarded both errors. It now includes the rotate and stop errors in its failure message, so a recurrence names the cause. No product code was changed for it; if it fails again, start from that message.

- CI on macOS: the serve-off reason in the header (`…/ws/.agentctl/control.sock exists and is not a socket`) was cut off by the long macOS temp path, so the user never saw why serve was off. `Model.shortPaths` now shows paths inside the workspace relative to it.

- CI on macOS: `HandOver` returned as soon as the successor's socket answered, but `serve` binds the socket before it writes its operator token (it may write the token only once it holds the lock), so a chat right after the handover failed with "serve is not running". `HandOver` now also waits for a fresh operator token file.

## Verification

- `gofmt -l .` empty; `go vet ./...` clean for GOOS=linux, windows and darwin; `make lint`; `make codemap-check` (after `make codemap`); `go run ./docs/gen docs/reference` produced no diff.
- After the review fixes: `gofmt`, `go vet` on linux, windows and darwin, `make lint`, `make codemap-check` clean; `go test -race -count=1 ./...` three times, all green (plus three runs of `./internal/...` with `GOMAXPROCS=2` and six CPU hogs). See "Review and fixes" for `TestRotateVsStop`.
- tmux walkthrough redone with `control.listen 127.0.0.1:17555`: the built-in serve listened on the port, `q` then `k` handed over, the detached `serve` (pid 554008) owned the port afterwards, `serve.pid` held `pid starttime`, `serve.log` showed both listeners. Processes killed by pid, tmux server removed.
- New tests: `registry_test.go` (dummy screen registers, opens by key from agents only, shows in help, duplicate id panics, help rows unchanged), `wizard_test.go` (create workspace and identity, checklist with "coming soon", runtime saved, form error, not quitting by accident, workspace without identity, teammate adds you, not a member of an opened workspace, data-driven checklist), `serve_test.go` (start, off policy, serve elsewhere, start failure, quit question, keep, ctrl+c twice, background policy, stderr capture, warning flash), `app/serve_test.go` (start/stop/status, refused when held, a real hand-over with a built binary: 4 failed probes of 53, worst gap 30 ms, chat works against the successor), `cli/tui_setup_test.go` (wizard in a terminal, error unchanged without one, identity-missing, broken config not caught, `config set tui.serve`).
- tmux walkthrough (`tmux -L test-tf`, built binary, empty dir, temp identity): welcome, form, created screen with the backup warning, checklist with three "coming soon" rows, agents screen with `serve: built-in`; started an agent from the CLI, `q` showed the question, `k` printed the pid and exited 0; the detached `serve --wait-lock 20s` had ppid 1 and its own session, `serve.log` and `serve.pid` were present, and a second TUI showed `serve: running (pid N)`. Killed by pid and removed the tmux server. Captures: `/tmp/claude-0/s/101639809651/scratchpad/tf/*.txt`.
- Not verified: Windows and macOS at runtime (vet only; the detach flags, the Windows `LockFileEx` lock and `SetStdHandle` are untested); a real terminal with animations on; the `control.listen` TLS listener inside the built-in serve (same code as `serve`, no test); a TUI killed by SIGKILL leaves `serve.pid` and the socket (the next start treats them as stale).
- Deviations: the detached serve takes a hidden flag `--wait-lock`; `NetworkListener` moved from `cli` to `app`; `ServeLock` writes `.agentctl/serve.pid`; stderr in the first-run session goes to the null device (there is no workspace for a log yet); `ctrl+c` asks the serve question like `q`.

## Follow-ups

- #25 enables checklist items by registering the target screen.
