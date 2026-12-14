# TUI: settings and launch screens

- **PR:** #25 (branch `tui-setup`)
- **Status:** in progress
- **Area:** `internal/app` (new `configset.go`, `providers.go`, `modcheck.go`, `launch.go`, `network.go`), `internal/cli` (config, provider, launch, doctor now call app), `internal/tui` (new `settings*.go`, `launch.go`, masked form field), `docs/tui.md`, `docs/getting-started.md`

## Goal

The maintainer asked: "Why is agentctl not a TUI? Currently I have to manually configure everything on my own." #24 made the TUI the front door (registry, wizard, built-in serve). This PR lets a user configure everything needed to run a first agent from the TUI, with no `config set` typing: a Settings screen (modules, provider API keys, network listener, general) and a Launch screen (the TUI form of `agentctl launch`). The first-run wizard's checklist already points at screens `settings` and `launch`, so it lights up when they register.

## Design

**Logic in app, CLI and TUI both call it.** Several operations only existed inside cobra commands, so they move into `internal/app` and the commands become thin callers (no behaviour change, same messages):

- `app.ConfigSet(key, value)` (moved from `config set`, with `setPath`, `toStrings` and the `control.*` branch). Returns whether the key is per-machine. `config set` and the TUI forms use it, so both validate the same way.
- `app.ProviderStatus()`, `app.SetProviderKey(name, key)`, `app.RemoveProviderKey(name)`, `app.ValidateKey` (moved from `provider set|list|remove` and `readKey`). Keys go only into the encrypted state; the audit entry holds the provider name only.
- `app.CheckModule(ctx, name)` (moved from doctor's `probeModule`, including the 10 s timeout); doctor calls it. The settings screen runs it after a save and shows ok/fail plus the fix hint.
- `app.ModuleForm(name)`: the module's `Info().Config` fields with the current value of each (from `agentctl.yaml`), so forms are built from module metadata (the same data `agentctl module info` prints), never hard-coded. Works for plugins. Built-in modules get no default list because `Info()` carries none; the example is shown as the placeholder.
- `app.Launch(LaunchOpts)` (moved from the `launch` command): validate everything first, create, bind each role (a `ConfirmBind` callback receives the plan; the CLI prompts, the TUI shows its bind modal), start. Errors keep the "created X and bound Y; next: ..." text. `app.ExpandWorkdir` expands `~` and checks the folder.
- `app.NetworkInfo()`: listen address, TLS hosts, BYO paths and the CA fingerprint (what `doctor` shows) for the network section.

**TUI.** Each screen is its own file and registers itself (key `S` and `L` from agents; both were free).

- `settings.go`: screen `settings` (id the checklist already uses), a list of the four sections; enter opens a section. Sections are sub-states of the same screen (`stateOf`), so `q`/esc steps back out of a section before leaving the screen.
- `settings_modules.go`: list of modules (built-in plus plugins) with configured/not; enter opens a form with one field per config key (required marked, example as hint). Save calls `ConfigSet` for each changed key, then `CheckModule`, shown inline (green ok, red message plus `fix:` hint). List-valued fields take YAML like `config set` does. Untrusted plugins are listed but not configurable (no run).
- `settings_providers.go`: three rows, "set" / "not set". `s` opens a one-field form with a masked input; `x` asks for confirmation then removes. The key is never rendered, never put in a message or in `tui.log`; the field is cleared right after saving.
- `settings_network.go`: shows `control.listen`, TLS hosts, BYO cert/key/CA and the fingerprint; `e` edits (form), saved via `ConfigSet`. Because serve binds the port at start, a save offers "restart the built-in serve now" (`app.StopBuiltinServe` then `StartBuiltinServe`); if serve is not the built-in one it says to restart `agentctl serve`.
- `settings_general.go`: runtime.default (choice), docker_image, container_user, clock_in.interval, clock_in.token_grace, tui.serve (choice auto, off, background), one form, each key through `ConfigSet`.
- `launch.go`: screen `launch`, a multi-step form: kind, then provider and model (byok), name, access (with the one-line meaning; `full` shows a warning), runtime (docker with no listener: a modal offers to open Network settings), workdir, task, then roles (multi-select modal list). A missing provider key shows an inline masked "set key now" field that saves through `SetProviderKey` before launching. Submit calls `app.Launch`; role plans go through the existing bind confirmation modal; success opens the agent's detail screen.
- Masked input: `field.secret` in `form.go` sets `textinput.EchoPassword`, and the form view never prints a secret field's value.
- Wizard: no change needed beyond the screens registering (item rows already point at `settings` and `launch`); the "coming soon" tests are updated.

**Rejected:** a generic key=value editor (the maintainer wants the module's own keys and hints); keeping logic in `cli` and calling the cobra command from the TUI (can prompt, prints, hard to test).

## Items

- [ ] 0. This plan.
- [ ] 1. app: `ConfigSet`, provider key functions, `CheckModule`, `ModuleForm`, `NetworkInfo`; CLI refactored onto them; tests.
- [ ] 2. app: `Launch`, `ExpandWorkdir`; `launch` command refactored; tests.
- [ ] 3. Masked form field; settings screen and the four sections; tests.
- [ ] 4. Launch screen; tests.
- [ ] 5. Wizard checklist enabled; docs/tui.md, docs/getting-started.md, docs/codemap.md, reference.
- [ ] 6. tmux walkthrough and gates.

## Out of scope

Role create/edit, team, sync, audit filters (#26); the AI assistant (#27).

## Review and fixes

(none yet)

## Verification

(to fill in)

## Follow-ups

(to fill in)
