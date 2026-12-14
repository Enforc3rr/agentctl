# 0024: TUI foundation: screen registry, first-run wizard, built-in serve

- **PR:** #24 (branch `tui-foundation`)
- **Status:** ready for review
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

None yet.

## Verification

- `gofmt -l .` empty; `go vet ./...` clean for GOOS=linux, windows and darwin; `make lint`; `make codemap-check` (after `make codemap`); `go run ./docs/gen docs/reference` produced no diff.
- `go test -race ./...`: everything passes except one flake: `internal/app` `TestRotateVsStop` ("a stopped agent kept a hash") failed twice when the whole repo's tests ran at once on a loaded machine, and passed 4 of 4 runs of the package alone and 5 of 5 of the test alone. It does not touch the new code (`ServeLock` only gained a pid file); not investigated further.
- New tests: `registry_test.go` (dummy screen registers, opens by key from agents only, shows in help, duplicate id panics, help rows unchanged), `wizard_test.go` (create workspace and identity, checklist with "coming soon", runtime saved, form error, not quitting by accident, workspace without identity, teammate adds you, not a member of an opened workspace, data-driven checklist), `serve_test.go` (start, off policy, serve elsewhere, start failure, quit question, keep, ctrl+c twice, background policy, stderr capture, warning flash), `app/serve_test.go` (start/stop/status, refused when held, a real hand-over with a built binary: 4 failed probes of 53, worst gap 30 ms, chat works against the successor), `cli/tui_setup_test.go` (wizard in a terminal, error unchanged without one, identity-missing, broken config not caught, `config set tui.serve`).
- tmux walkthrough (`tmux -L test-tf`, built binary, empty dir, temp identity): welcome, form, created screen with the backup warning, checklist with three "coming soon" rows, agents screen with `serve: built-in`; started an agent from the CLI, `q` showed the question, `k` printed the pid and exited 0; the detached `serve --wait-lock 20s` had ppid 1 and its own session, `serve.log` and `serve.pid` were present, and a second TUI showed `serve: running (pid N)`. Killed by pid and removed the tmux server. Captures: `/tmp/claude-0/s/101639809651/scratchpad/tf/*.txt`.
- Not verified: Windows and macOS at runtime (vet only; the detach flags and flock-less `TryLocalLock` on Windows are untested); a real terminal with animations on; the `control.listen` TLS listener inside the built-in serve (same code as `serve`, no test); a TUI killed by SIGKILL leaves `serve.pid` and the socket (the next start treats them as stale).
- Deviations: the detached serve takes a hidden flag `--wait-lock`; `NetworkListener` moved from `cli` to `app`; `ServeLock` writes `.agentctl/serve.pid`; stderr in the first-run session goes to the null device (there is no workspace for a log yet); `ctrl+c` asks the serve question like `q`.

## Follow-ups

- #25 enables checklist items by registering the target screen.
