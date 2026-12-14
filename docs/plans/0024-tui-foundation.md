# 0024: TUI foundation: screen registry, first-run wizard, built-in serve

- **PR:** #24 (branch `tui-foundation`)
- **Status:** in progress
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
- [ ] 1. Screen registry; migrate agents, detail, roles, catalogue, audit, who, chat pane.
- [ ] 2. `docs/for-agents.md` recipe.
- [ ] 3. Wizard, checklist, not-a-member screens; `RunSetup`; cli wiring.
- [ ] 4. `app.StartBuiltinServe`, `ServeState`, `HandOver`; `serve --wait-lock`; `tui.serve` config.
- [ ] 5. Serve status line, quit prompt, stderr capture.
- [ ] 6. Tests, docs/tui.md, `make codemap`.
- [ ] 7. tmux walkthrough, verification.

## Out of scope

Settings and launch screens (#25), remaining CLI features in the TUI (#26), AI setup assistant (#27). Phase 3 work in `internal/control`, `internal/runtime`, `internal/agentrun` is untouched.

## Review and fixes

None yet.

## Verification

Not yet run.

## Follow-ups

- #25 enables checklist items by registering the target screen.
