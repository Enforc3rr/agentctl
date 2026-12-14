# Recipes for coding agents

The longer guide behind [AGENTS.md](../AGENTS.md). Each recipe lists the files to touch and the tests to add, copied from how the existing code does it. Always finish with `make lint test`, and add a `docs/plans/NNNN-slug.md` for the PR.

Rule of thumb: logic goes in `internal/app` (shared by CLI and TUI), thin wrappers go in `internal/cli` and `internal/tui`.

## Add a CLI command

1. Add the operation to `internal/app` (a method on `*App`, for example in `internal/app/unused.go` or `who.go`). Return data, not formatted text.
2. Add the cobra command in `internal/cli/<topic>.go` as `func fooCmd() *cobra.Command`, using `openApp(cmd)`. Honour the globals `g.json` (use `printJSON`) and `g.yes` (confirmations; see `confirm` helpers in `root.go`). Return `&ExitError{Code: n}` for a specific exit code (`exit.go`).
3. Register it in `NewRoot()` in `internal/cli/root.go` (the `root.AddCommand(...)` list). For a subcommand, add it in the parent's constructor (for example `agentCmd()` in `agents.go`).
4. Tests: `internal/app/<topic>_test.go` for the operation (in-memory fake module); `internal/cli/<topic>_test.go` using `setup(t)` and `run(t, args...)` from `expire_test.go`. Cover the `--json` output and the failure exit.
5. Docs: regenerate the reference with `go run ./docs/gen docs/reference`, and mention the command in `docs/cli.md`. Add a section to `test/e2e.sh` if the command touches a module or runtime; run `make e2e`.

## Add a TUI screen

Screens register themselves; you do not edit `internal/tui/tui.go`.

1. Create `internal/tui/<screen>.go`. Declare its id (`const scrSettings screen = "settings"`) and a type that implements `Screen` (`internal/tui/registry.go`): `ID`, `Title` (the crumb), `Init` (runs each time it opens: reset, start loading), `Update` (a key), `View` (body and footer hints), `Keys` (`OpenKey{Key: "S"}`: keys that open it from the agents screen, or from `From`), `Help` (`HelpRow{Section, Key, Text}` rows for `?`; new sections show after the built-in ones). Simple screens can fill in `ScreenFuncs` instead (see `audit.go`, the smallest). Follow `audit.go` or `roles.go`; reuse styles from `styles.go`, `modal.go` and `form.go`.
2. Register it: `func init() { register(mine{}) }`. That is the whole wiring: the open key, crumb, `?` rows and view come from the registry. Optional interfaces: `Typer` (a text input has focus, so `q` and `?` are text), `MsgHandler` (the screen owns message types from its own commands, so no `case` in `update`), `Fallback` (messages nobody handled, for a text input), `Rooted` (`q` quits from it, like the agents screen).
3. Keep state out of `Model`: `st := stateOf(m, scrSettings, func() *settingsState { return &settingsState{} })`. Open it from code with `m.open(scrSettings)` (that runs `Init`).
4. Call `internal/app` for data; do not read the workspace directly. Slow work goes in a `tea.Cmd` (`cmds.go`) that returns a message type your `MsgHandler` handles.
5. To enable a first-run checklist row, register the screen the row points at (`connect a module` and `add an API key` point at `settings`, `launch an agent` at `launch`; see `wizard.go`), or call `registerChecklist` with your own item.
6. Tests: build a model on a temp workspace (see `serve_test.go` for a plain one, `tui_test.go` for one with a plugin), send `key("...")`, call `drain`, assert on `m.View()`. `registry_test.go` shows a dummy screen that registers and opens by key. Honour `AGENTCTL_NO_ANIMATION`. Check it for real with the tmux recipe in [testing.md](testing.md#driving-the-tui-headlessly). Update `docs/tui.md`.

## Add a module capability (optional interface)

Optional capabilities (`check`, `permissions`, `edit`, `usage`) are additive.

1. Define the Go interface in `internal/module/module.go` next to `Checker`, `PermissionRefs`, `PermissionEditor`, `UsageReporter`.
2. Add a `Cap...` constant and an `As...` accessor in `internal/module/capabilities.go`. For plugins, the accessor returns an adapter (like `extChecker`) that calls the method over the protocol only if the plugin declared the capability; built-in modules are found by type assertion.
3. Implement it in built-in modules (`internal/modules/<name>/`) and the fakes if needed.
4. Use it from `internal/app` through the accessor, never by type-asserting directly, so plugins work too.
5. Document the method in `docs/writing-a-module.md` (Optional methods), and add it to the example plugins in `examples/modules/`.
6. Tests: `internal/module/external_test.go` (plugin side, run through the example plugin) and the module's own `*_test.go`. Check `agentctl module info NAME` prints it under `Supports:`.

## Add a module

Scaffold with `make new-module NAME=x [PLUGIN=1]`, then see [writing-a-module.md](writing-a-module.md) and the module section of [CONTRIBUTING.md](../CONTRIBUTING.md). A built-in module touches `internal/modules/x/x.go` (registers in `init()` with `module.Register`), `internal/modules/all/x.go` (blank import), `internal/fakes/x.go` (the scaffold writes a strict stub), `internal/modules/x/x_test.go`, `docs/modules/x.md`, and `cmd/fakecloud` if it serves the fake.

## Change the state format

State is `model.State` in `internal/model/model.go`, saved encrypted to `state.age` by `internal/workspace/workspace.go`.

- **Adding an optional field that an old build can safely ignore**: add it with `yaml:"name,omitempty"`. No version change. Old builds drop unknown fields on their next save, so this is only safe when losing the field does no harm.
- **A field an old build would silently drop and so corrupt behaviour** (like expiry, or the managed spec): bump `model.StateVersion`, and have `State.FormatVersion()` return the new number only when the new field is in use, so workspaces that do not use it still open in older builds. `Load` refuses a state newer than `StateVersion` with "written by a newer agentctl".
- Never rename or remove a field without a migration in `Load`. Secrets stay in `State.Secrets` (tagged `json:"-"`).
- Tests: `internal/workspace/workspace_test.go` (`TestStateVersion` is the model: write, check the version, reload) and `internal/model/model_test.go`. Test that an old-format file still loads. Note the change in `docs/concepts.md` or `docs/team-and-security.md` and the plan.

## Add a control-protocol message

The control socket (`internal/control`) is a JSON-lines protocol. Agents authenticate with a per-agent token; the operator (CLI/TUI) with an operator token.

1. Add any new request fields to `Request` (and `Response`) in `internal/control/server.go`. Keep lines under `MaxLine` (64 KiB).
2. Register the handler: `s.Handlers["name"]` for an agent message, `s.OpHandlers["name"]` for an operator message, in `NewServer` (`server.go`) or alongside chat in `chat.go` (`Server.EnableChat`, see `send`, `recv`, `chat.send`). If it long-polls, add the type to `isLong` so it takes a poll slot.
3. Add a client call in `internal/control/client.go`. Sanitise any text you store (see `Chat.Append`) and never log tokens.
4. Surface it from `internal/app/control.go` or `chat.go`, and from the CLI (`internal/cli/serve.go`, `chat.go`) if users need it.
5. Tests in `internal/control/control_test.go` or `chat_test.go`: use `shortDir(t)` for the socket directory (macOS path limit), cover a bad token, a too-large line and a timeout. Update `docs/chat.md` or `docs/managed-agents.md`.

## Add a managed-agent driver

A managed agent is started by `agentctl agent start` or `agentctl launch`: the local runtime runs the hidden `agentctl agent-run` supervisor, which picks a driver in `internal/agentrun` by the agent's kind. `agentctl serve` only carries its chat and heartbeats.

1. Add the kind constant in `internal/model/model.go` (`KindClaudeCode`, `KindCodex`, `KindBYOK`) and allow it in `internal/model/managed.go` (the managed-kind check and its error text, plus spec validation).
2. Implement `agentrun.Driver` (`Turn(ctx, prompt) (reply, err)`) in `internal/agentrun/<kind>.go` and add a `Factory` to the `factories` map in `driver.go` (or `Register` from `init()` like `byok.go`). Add the CLI binary it needs to `binaryFor`.
3. Never put the provider key in argv or `Env`; it arrives as `Config.APIKey` from `AGENTCTL_LLM_API_KEY` and `ChildEnv` strips agentctl variables from child processes. Log through `Config.Log`.
4. Platform code: process handling lives in `proc_unix.go` / `proc_windows.go`.
5. Tests in `internal/agentrun/`: argument building (`TestClaudeArgs` style), stream parsing (`stream_test.go`), and a fake driver via `agentrun.Register` for the supervisor. For provider APIs use an `httptest` server (`byok_test.go`); never a real API. End to end tests: `internal/cli/managed_e2e_test.go`, using `os.MkdirTemp("", "ac")` for sockets.
6. Update `docs/managed-agents.md`, and the TUI create form (`internal/tui/create.go`) if the kind is user-selectable.

## Add a runtime

`internal/runtime` implements `local`, `docker` and `none`. Add the type in `runtime.go`, keep OS-specific process code in `proc_unix.go` / `proc_windows.go`, add tests beside `local_test.go`, and update `docs/runtimes.md`.
