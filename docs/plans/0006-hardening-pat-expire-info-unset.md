# 0006: Harden PAT roles, expire by binding id, plugin info timeout, role update --unset

- **PR:** #6 (branch `hardening`)
- **Status:** merged (be9a747, 2026-12-12)
- **Area:** `internal/modules/github`, `internal/app`, `internal/cli`, `internal/module/external.go`, `docs/modules/github.md`, `docs/cli.md`, `docs/writing-a-module.md`

## Goal

Four items from the review nits of earlier PRs: GitHub PAT roles silently ignored settings that mean nothing for a PAT; `agentctl expire` matched bindings by name; a plugin `info` call had a 5-minute timeout; and there was no way to remove a spec key from the CLI, which the PAT fix needed.

## Design

- **PAT roles.** A PAT grants whatever the token can do, so `permissions` and `installation_id` on an `auth: pat` role were ignored. `ValidateRole` (create, update, add) now refuses them with the fix command, and `AddPermissions` refuses a PAT role. The rule is in validation only, not `parseSpec`, so roles saved before it still bind and sync.
- **Expire by id.** `ExpiredBinding` carries `BindingID` (`binding_id` in `--json`); `Expire` removes by that id. Otherwise an agent deleted and re-created with the same name between listing and confirmation could lose its new binding.
- **Plugin `info`.** A 30 s timeout (`infoTimeout` in `internal/module/external.go`) and `cmd.WaitDelay = 2s`, so a killed plugin whose child keeps stdout open no longer hangs the call.
- **`role update --unset KEY`.** Dotted paths, repeatable; an unknown key is an error.

## Items

- [x] 1. `ValidateRole` rejects `permissions` and `installation_id` for PAT auth: `internal/modules/github/github.go`.
- [x] 2. `AddPermissions` refuses a PAT role: `internal/modules/github/edit.go`.
- [x] 3. `ExpiredBinding.BindingID`, remove by id: `internal/app/app.go`, `internal/cli/expire.go`.
- [x] 4. Plugin `info` timeout and `WaitDelay`: `internal/module/external.go`.
- [x] 5. `--unset` flag and `unsetPath`: `internal/cli/roles.go`.
- [x] 6. Docs: `docs/modules/github.md`, `docs/cli.md`, `docs/writing-a-module.md`, regenerated `docs/reference/agentctl_role_update.md`.
- [x] 7. Tests: PAT validate and add refusal (`github_test.go`); `TestExpireMatchesBindingID` (fails with the old lookup); `TestInfoTimesOut` with a plugin whose `sleep` child holds stdout (returns in about 2.3 s); `TestRoleUpdateUnset`.

## Out of scope

- Dotted `--set` replacing sibling keys (found here, fixed in 0007).
- Making `info` cancellable through the caller's context.

## Review and fixes

The review found no blockers and confirmed legacy PAT roles still bind and sync. Fixed in the follow-up commit:

1. Legacy PAT roles were stuck: a role saved with `permissions` and `installation_id` could not even take `role update --description x`, `--set pat_secret=...` or `role remove` (which writes `permissions: {}`, and the key's presence tripped the check). The error named one key at a time, so the hint `--unset permissions` then failed on `installation_id`. Fix: `UpdateRole` skips `ValidateRole` when the spec is unchanged (`TestUpdateRoleUnchangedSpecSkipsValidation`); the error names every ignored key with one command (`agentctl role update <role> --unset permissions --unset installation_id`); empty values count as absent (`TestPATErrorNamesAllKeysAndIgnoresEmpty`); the GitHub docs give the cleanup.
2. `Expire` with an empty `BindingID` matched nothing and returned success with no error and no audit entry (a caller using the old struct shape compiled fine). Fix: it records an error and removes nothing (`TestExpireWithoutBindingIDFails`).
- Nits fixed: `old` is a deep copy (`module.CopySpec`) so `unsetPath` cannot mutate it; the `WaitDelay` comment says plugins must not leave daemons holding stdout (a plugin that exits 0 but leaves one now fails after 2 s with a "WaitDelay expired" error); the error text says `<role>`, not `ROLE`.
- Not changed: dotted `--set` wiping siblings (0007); `--set owner=zz --unset owner` in one call ends up unset (sets run first, then unsets); the empty `role.update` audit detail (0007); `infoTimeout` as a package variable (no parallel tests).

## Verification

- `go test -race ./...` (`TestInfoTimesOut` run 20 times under `-race`, stable), vet for linux and windows, gofmt.
- Manual: PAT role with `permissions` refused with the `--unset` hint; `role add` on a PAT role refused; `expire --dry-run --json`; the reviewer also built old and new binaries and exercised a legacy PAT role.
- Not verified: real GitHub PATs.

## Follow-ups

- Open (not re-verified): `--set owner=zz --unset owner` in one command ends up unset; sets run first, then unsets.
