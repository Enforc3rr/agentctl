# 0033: New agent: two-step wizard with module roles

- **PR:** #33 (branch `agent-wizard`)
- **Status:** merged (2026-12-16)
- **Area:** `internal/tui`, `internal/app`, `docs/tui.md`

## Goal

Prateek (2026-12-16): move "what permissions to give" to the next screen, and have them come from the roles he configured; step 1 is name, agent, runs in, modules (AWS, GCP, GitHub, Kubernetes, plugins) and optional instructions; step 2 suggests pre-configured roles per module or creates new ones; an agent can have several roles.

## Design

- **Step 1** is the #31 form (`launchForm`, `internal/tui/launch.go`) without the permissions, repositories and namespace fields. Order: name, agent, runs in, model (API agents only), modules, instructions. Instructions are stored as `Spec.Task`. `Custom program…` still opens `newAgentForm` (its roles are not asked there: a custom program is created by that form as before, the permissions of the old form were never part of it).
- **Modules** is a multi-select over `app.LaunchModules()` (built-ins, then trusted plugins; a module is "set up" when `modules.<name>` has config, the same test as Settings). Unset ones are dimmed with "(not set up)"; `space` on one opens the same "module is not set up, open Settings" modal the presets used. Small additive form hooks: `field.onToggle` (veto a tick) and `field.dimmed`.
- **Step 2** is `permsStep` (`internal/tui/launch_perms.go`), the body of a second `*form` (`form.ext`, so busy state, the error line, the key prompt, the Docker listener and build offers and the launch progress all work as before). It is a new card, so the existing card-open motion plays on the step change and is settled with animations off. One section per module; rows are existing roles (`app.RoleOptions`: bound-to-other-agents first, then by name), the module's presets, then `+ New role…`. A preset with a parameter gets an inline input row (repositories required, namespace default `default`) instead of a field in step 1. A note under each section lists what is ticked and the presets' warnings. Rows are drawn with the #32 selection bar and the keycap footer; the card scrolls to keep the cursor row visible (80x24).
- **Launch**: `startLaunch` is the old tail of `submitLaunch` (preset checks, Docker listener, warning confirm, key prompt, `launchKey`, `app.Launch`). `app.LaunchOpts` already took `Roles` and `Presets` lists and the CLI already repeats `--role` and `--preset`, so no app or CLI change was needed for several roles; new in `internal/app/launch_modules.go`: `LaunchModules`, `RoleOptions`, `RoleSummary`, `ModuleLabel`.
- **`+ New role…`** calls `m.openNewRole(module, onCreated)` (contract with #34). Until #34 merges, `internal/tui/newrole_shim.go` wraps today's `create.go` form: `onCreated` fires from the `roleCreatedMsg`, and cancelling returns to step 2 through a new `form.onClose` hook. Whoever merges second deletes the shim.
- `esc` on step 2 returns to the same step-1 form object, so nothing typed is lost.

## Items

- [x] 1. `app.LaunchModules`, `RoleOptions`, `RoleSummary`, `ModuleLabel` (+ test).
- [x] 2. Step 1: new field order, modules multi-select, instructions, no permissions field.
- [x] 3. Step 2 card: sections, presets with inline parameters, notes, scrolling, keys.
- [x] 4. `openNewRole` shim and the return to step 2 (ticked on create, back on cancel).
- [x] 5. Several roles and presets per agent end to end; failure keeps the agent and names the roles.
- [x] 6. Tests (120x36 and 80x24), tuishots screens, `docs/tui.md`, `docs/managed-agents.md`.
- [x] 7. Headless walkthrough in tmux.

## Out of scope

The role-creation form itself and the AI role designer (#34); other screens (#35).

## Review and fixes

- Prateek approved a mockup first (step indicator, aligned role rows, a summary line). The first build missed it: shaded option blocks, gaps in the selection bar, no step indicator. All fixed to match.
- Independent review, no blockers. Fixed:
  - after a partial bind failure step 2 stayed editable, and a second ctrl+s failed with "agent already exists" (renaming created a second agent): the wizard now closes and shows what was created, what failed and how to give the missing roles;
  - instructions are checked against `model.MaxTask` on step 1, not only at launch;
  - going back and forward keeps step-2 ticks for modules that are still ticked;
  - preset parameters are keyed per preset (`LaunchOpts.PresetArgs`), so two presets sharing a parameter name no longer overwrite each other;
  - the `newRoleHooks` entry is removed when a role form is cancelled.
- The Settings detour from an unset module asks first, because the half-filled form is not kept.
- The old form's `repositories` and `namespace` fields moved into step 2 as rows under the ticked preset.
- `PreviewKey` in `internal/tui/preview.go` gained `ctrl+s` and space, so tuishots can drive the wizard.

## Verification

`internal/tui/launch_wizard_test.go` (step 1 fields and order, no modules launches at once, unset module offers Settings, role order, back keeps values, several roles bound with a plan each, declined bind, preset warning, inline parameters, new role comes back ticked, listener on step 2, fits 120x36 and 80x24, Custom). `internal/app/launch_modules_test.go`. Frames: `go run ./tools/tuishots -out .../frames-33` (`new-agent-modules`, `new-agent-permissions`).

## Follow-ups

- Instructions are a single-line input: a multi-line widget belongs in `form.go` with #34's widgets.
- Going to Settings from an unset module drops the half-filled step 1 (as the presets did).
- The backdrop re-dims on the step change (the card-open motion restarts); a card-to-card crossfade that keeps the dim would be smoother.
- Delete `newrole_shim.go` once #34 lands `openNewRole`.
