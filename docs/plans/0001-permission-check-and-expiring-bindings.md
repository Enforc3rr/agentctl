# 0001: Permission check and time-boxed bindings

- **PR:** #1 (branch `feat/permission-check-and-expiring-bindings`)
- **Status:** merged (4e7fc25, 2026-12-11)
- **Area:** `internal/app`, `internal/cli`, `internal/model`, `internal/module`, `internal/modules/*`, `internal/workspace`, `internal/tui`, `docs/concepts.md`, `docs/cli.md`

## Goal

Two gaps from Phase 1. First, role specs were not checked against the module's catalogue, and IAM accepts a mistyped action silently, so an agent just never got the permission. Second, access had no end: an agent kept a role until someone unbound it. This PR checks permission names with a did-you-mean hint and lets a binding expire, in line with zero standing privilege for agents.

## Design

- **Permission check.** New optional interface `module.PermissionRefs` (`RolePermissions(spec) []string`) in `internal/module/module.go`. `App.CheckPermissions` (`internal/app/permcheck.go`) loads the module catalogue and reports `UnknownPermission` entries with close matches. Globs such as `s3:Get*` are valid if they match at least one catalogue id; AWS actions compare case-insensitively. If the catalogue cannot be loaded (offline, no kubeconfig) the CLI warns and saves. `--no-check` skips it. AWS, GCP, GitHub and Kubernetes implement the interface; plugins did not yet.
- **Expiry.** `Binding.ExpiresAt` (`internal/model/model.go`, `expires_at`). `agentctl bind AGENT ROLE --for 4h | --until RFC3339`, at most 90 days. Credentials are refused for an expired binding (`creds`, `run`, `refresh`, `agent start` go through `IssueCredentials`, check `!now.Before(ExpiresAt)`). Cloud resources stay until `agentctl expire` runs, which is documented, because nothing runs by itself.
- **State format 2.** An older build would decode state without knowing `expires_at`, save, and make the binding permanent. The state now carries a format version, 2 when any binding has an expiry, and a build refuses a newer format.
- **Display.** `perms`, `agent show` and the TUI show `expires in 3h12m` or `EXPIRED`.

## Items

- [x] 1. Add `PermissionRefs` and implement it in `aws.go`, `gcp.go`, `github.go`, `kube.go`.
- [x] 2. `App.CheckPermissions` and did-you-mean suggestions in `internal/app/permcheck.go`, with tests in `permcheck_test.go`.
- [x] 3. Wire the check into `role create` and `role update` in `internal/cli/roles.go`; add `--no-check`.
- [x] 4. Add `Binding.ExpiresAt` and an `Expired(now)` helper in `internal/model/model.go`.
- [x] 5. `App.BindExpiring` in `internal/app/app.go`; `bind --for`, `--until`, `--permanent`, with `parseExpiry` in `internal/cli/expire.go`.
- [x] 6. Skip expired bindings in credential issue with a warning; skip them in `sync`.
- [x] 7. `agentctl expire [--dry-run] [-y] [--json]`: `App.ListExpired`, `App.Expire`, audit entry `unbind.expired` (`internal/cli/expire.go`, `internal/app/expire_test.go`).
- [x] 8. Show expiry in `perms`, `agent show` and `internal/tui/detail.go`.
- [x] 9. State format 2 and the refuse-newer check in `internal/workspace/workspace.go` (`workspace_test.go`).
- [x] 10. Docs: `docs/concepts.md` (Expiring bindings), `docs/cli.md`, `docs/team-and-security.md`, regenerated `docs/reference/` (`agentctl_expire.md`).
- [x] 11. e2e section 4: a typo'd role is rejected, a 1-second binding is expired by `agentctl expire`.

## Out of scope

- Plugins taking part in the check (done in 0004).
- Editing a role's permissions one at a time (0003).
- Automatic expiry without a scheduler: run `agentctl expire -y` from cron or CI.

## Review and fixes

An independent review approved with fixes. All fixed in `84f762f` (PR branch commit) except item 5.

1. Re-binding an expired binding without `--for` or `--until` printed "Bound" but left it expired: `creds` still refused and the next `expire` deleted it. `sync` also re-applied cloud permissions for dead access. Fix: the re-bind is refused with a message to pass `--for` or `--until`; new `--permanent` removes an expiry; `sync` skips expired bindings.
2. `role update --description ...` checked the whole existing spec, so a role saved before the check, or with `--no-check`, or with an id since dropped from the catalogue, could not be edited. Fix: check only the ids the update adds.
3. An older binary would drop `expires_at` when saving shared state, silently making a time-boxed binding permanent. Fix: state format 2 and the refuse-newer check. Builds from before this check (unreleased) do not have it; `docs/team-and-security.md` says so.
4. The catalogue load could add latency (AWS lists all managed policies; Kubernetes does API discovery). Fix: a 20 s timeout, treated as "could not check", and no load at all when the update adds no ids.
5. `Expire` resolved agent and role by name, so a deleted and re-created agent of the same name could be matched. Not changed here: `Expire` re-checks expiry under the lock, which already handles a concurrent renewal. Fixed later by keying on binding id (0006).
- Nit: `--for 500ms` was truncated to the second after the future check and could be expired on creation. Fixed by truncating first. Clock skew between team machines (expiry uses each machine's clock) is documented.
- Not changed: GitHub's check never fires because `ValidateRole` already rejects unknown names; `perms --json` exposes the expiry only as text.

## Verification

- New unit tests: matching and suggestions, expiry parsing, credentials skipped when expired, `expire` (including re-bind of an expired binding, `--permanent`, description-only update, old and newer state formats).
- `go test -race ./...` and `make e2e` passed locally.
- Not verified: the AWS catalogue check against a real account (moto only); cross-machine clock skew.

## Follow-ups

- `ModulePerms.Expiry` (used by `perms --json`) is still the human text (`expires in 3h12m`), not a timestamp. `agent show --json` has `expires_at`.
