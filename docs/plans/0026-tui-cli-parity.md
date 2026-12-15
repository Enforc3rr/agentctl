# TUI: parity with the CLI and a command palette

- **PR:** #26 (branch `tui-parity`)
- **Status:** merged (2026-12-14)
- **Area:** `internal/app` (new `team.go`, `secrets.go`, `sync.go`, `auditfilter.go`, `plugins.go`, `agentlogs.go`; `doctor.go` moved here from `internal/cli`), `internal/tui` (new screens and `palette.go`), `internal/cli` (thin wrappers), `docs/tui.md`

## Goal

The maintainer asked for a TUI that does everything the CLI does, so nobody has to configure things by hand. #24 built the screen registry and wizard, #25 covers settings (modules, providers, network, general) and launch, #27 the AI assistant. This PR audits every CLI command against the TUI, fills the rest, and adds a command palette (`:` or `ctrl+p`) that lists every action by name, with its key, and filters as you type. The palette is the main way to discover what the TUI can do.

## Design

**Palette.** `internal/tui/palette.go`. `registerAction(Action{Name, Group, Key, Run})` is called from each screen file's `init()`, like `register`. The palette is a registered screen (`palette`) with a text input and a fuzzy filter (every typed character must appear in order in the action name, case-insensitive; consecutive and early matches rank first). `:` and `ctrl+p` open it from any screen when no text input, modal or form has focus (a three-line addition in `tui.go`). Enter closes it and runs the action in the context of the screen it was opened from. Actions that need an agent use the selected agent (agents list or detail screen) or open an agent picker. Each row shows the key that does the same thing, or `palette` when the palette is the only way.

**Logic in `internal/app`.** Code that only lived in `internal/cli` moves to `app` so both front ends call it: `RunDoctor` (moved with its checks, `CheckResult`), team (`TeamList`, `TeamAdd`, `TeamRemove`), secrets (`SecretNames`, `SetSecret`, `RemoveSecret`), sync (`CheckBinding`, `SyncPlan`, `SyncApply`, the drift rows of `sync --check`), `FilterAudit` (agent, action, since, limit), `PluginInfos` (name, path, sha256, trusted), `AgentLogs` (tail of the runtime's log). The CLI keeps its flags and output; its tests keep passing through aliases.

**Secrets.** Secret values (`secret set`) are typed only into a masked field (`textinput` with `EchoPassword`), never shown again, never logged, never in argv. The secrets screen shows names only. `provider/*` names are refused (they belong to #25's provider screen), as in the CLI.

**Confirmations.** Delete role, remove team member, remove secret, revoke agent, purge orphan, apply sync, expire, and trust plugin all open a modal with `n` (cancel) as the default option.

**New direct keys** (all from the agents screen, none of S, L, A, which #25 and #27 use): `T` team, `K` secrets, `H` doctor, `Y` sync, `O` orphans, `I` plugins. Inside screens: roles `e` edit permissions, `d` delete, `b` bind to an agent; audit `f` filter.

## CLI to TUI parity

| CLI command | TUI |
|---|---|
| `init`, `keygen` | first-run wizard (#24) |
| `whoami` | team screen header (name, key, workspace), palette "Show my public key" (new) |
| `version`, `help`, `completion`, `tui` | CLI only (shell and meta commands) |
| `agent list`, `agents` | agents screen |
| `agent create` | agents `n` |
| `agent show`, `perms AGENT` | agent detail screen (tabs per module) |
| `agent start`, `agent stop` | agents and detail `s`, `x` |
| `agent delete` | agents `d` (modal with cloud resource choice) |
| `agent enroll` | agents and detail `e` |
| `agent revoke` | palette "Revoke agent access" (new, confirm) |
| `agent rotate-token` | palette "Rotate agent token" (new) |
| `agent logs` | palette "Show agent logs" (new, scrollable viewer) |
| `refresh` | palette "Refresh credentials of running agents" (new) |
| `creds AGENT --write` | palette "Write agent credential files" (new; shows the folder, never the values) |
| `creds AGENT` printing env or json | CLI only: it would print live credentials on the screen; use `--write` or the CLI |
| `run AGENT -- CMD` | CLI only: runs a child process on your terminal with credentials in its environment |
| `chat` | detail `c` |
| `bind`, `unbind` | detail `b`, `u`; roles `b` (new, pick an agent) |
| `role list`, `role show` | roles screen, `enter` |
| `role create` | roles `n` |
| `role update` (whole spec, `--spec-file`, `--set`, `--unset`) | CLI only for file and whole-spec edits; roles `e` (new) covers add and remove of permissions |
| `role add`, `role remove` | roles `e` (new: two fields, checked against the catalogue like `role create`) |
| `role delete` | roles `d` (new, confirm) |
| `catalog MODULE QUERY` | catalogue screen `c` |
| `who PERMISSION` | roles `w`, `who` screen |
| `unused AGENT` | palette "Unused permissions of an agent" (new screen) |
| `sync`, `sync --check`, `--role`, `--agent` | sync screen `Y` (new): drift per binding, `a` apply with the plan in a confirm modal; exit codes are CLI only |
| `expire`, `expire --dry-run` | sync screen `e` (new: lists expired bindings, confirm) |
| `orphan list`, `orphan purge` | orphans screen `O` (new, purge confirm) |
| `team list/add/remove` | team screen `T` (new) |
| `secret list/set/remove` | secrets screen `K` (new, masked input) |
| `audit` (`--limit`, `--agent`) | audit screen `a`; `f` filter by agent, action, since, limit (new) |
| `doctor` | doctor screen `H` (new, fix hints) |
| `module trust` | plugins screen `I` (new: path and sha256 shown, confirm) |
| `module list`, `module info`, `config show/set/unset`, `provider set/list/remove`, `launch`, `serve ca` | #25 |
| `serve` | built-in serve (#24) |
| `heartbeat`, `inbox`, `reply`, `join`, `agent-run` | CLI only: they run inside an agent or on the agent's machine |

## Items

- [x] 0. This plan.
- [x] 1. Move the doctor checks into `internal/app` (`RunDoctor`, `CheckResult`); the CLI keeps aliases.
- [x] 2. App layer: team, secrets, sync and drift, audit filter, plugin infos, agent logs, with tests.
- [x] 3. Palette (`palette.go`), action registry, `:` and `ctrl+p`.
- [x] 4. Screens: team (with whoami), secrets, doctor.
- [x] 5. Screens: sync (with expire), orphans, plugins.
- [x] 6. Roles: edit permissions, delete, bind; audit filter.
- [x] 7. Agent actions in the palette: revoke, rotate token, logs viewer, creds, refresh, unused.
- [x] 8. Tests (happy and error path per screen), `docs/tui.md`, codemap, reference, tmux walkthrough.

## Out of scope

Settings and launch (#25), the AI assistant (#27). Whole-spec role edits from a file stay in the CLI.

## Review and fixes

- `registry_test.go` used key `D` for its dummy screen and expected the exact help sections; both collided with new screens. The dummy now uses a backtick, the section check only requires the built-in order as a prefix, and `TestHelpViewUnchanged` stops at the "More" section.
- Deviation from the table: `role bind/unbind` from the agent screen already existed; the roles screen got `b`. `CheckAddedPermissions` is a new app function (the CLI keeps its own copy of the check for now: follow-up).

Review of the pushed PR:

- **Blocker: `usageLines` crashed on a never-used permission.** It formatted `row.LastUsed` before checking it for nil. Now it checks first; `TestUsageLinesNeverUsed` covers it.
- **Blocker: removing yourself from the team.** Scenario: pressing `x` then `y` on your own row re-encrypted the state without your key and locked you out. Now it is refused when you are the last member, and otherwise opens a form that explains the loss and needs your name typed exactly (`TestTeamRemoveYourselfNeedsYourName`; last-member refusal in `TestTeamScreen`).
- **Sync apply applied a fresh plan, not the approved one.** `app.SyncApply` now takes the approved plan, re-plans, and applies nothing if the real changes differ; it returns `*PlanChangedError` with the new plan and the TUI shows it in a new confirm modal (`TestSyncApplyReplansWhenPlanChanged`, `TestSyncCheckAndApply`).
- **"Refresh all" rotates tokens**, so it now asks first (`TestRefreshAllAsksFirst`).
- **Palette role actions used a stale roles cursor.** They now use the selected row only when the roles screen is current, otherwise they ask which role (`TestPaletteRoleActionsPickTheRoleNow`).
- A modal opened by an option of another modal (the pickers) was closed again by the key handler; `onKey` now closes only the modal that handled the key.
- **CLI `team add` and `team remove` restored to main's behaviour and text.** `TeamAdd` no longer trims or checks the name (the key check stays in the CLI, before opening the workspace, as on main); the "note: you are removing yourself; you will lose access after this." line prints before the removal again. The stricter key check lives only in the TUI form.

- **Windows CI: `TestPluginInfosAndTrustHash` found no plugin.** The test wrote `agentctl-module-demo`; on Windows `module.Discover` only accepts `agentctl-module-NAME.exe` (`pluginName`), so `PluginInfos` was right and the test wrong. The test now names the file `.exe` on Windows (it is only hashed, never run). The other plugin tests skip on Windows because their fake plugins are shell scripts; this one needs no shell, so it runs there.

## Verification

See the final report of the PR; gates run: gofmt, go vet for linux/windows/darwin, `go test -race ./...` twice, codemap, lint, reference.
Tests: `internal/tui/parity_test.go` (palette, team, secrets masking, doctor, sync and expire, orphans purge, plugin trust incl. a file that changes under the modal, roles bind/edit/delete, audit filter, agent palette actions; each with an error path), `internal/app/parity_test.go`. Not verified: sync apply of a drifted binding (no fake module drifts), logs of a running docker agent.

## Follow-ups

None yet.
