# 0009: agentctl who, the permission to roles to agents lookup

- **PR:** #9 (branch `who-has`)
- **Status:** merged (44ed3a0, 2026-12-12)
- **Area:** `internal/app/who.go`, `internal/cli/misc.go`, `internal/cli/roles.go`, `internal/module/capabilities.go`, `internal/tui/who.go`, `internal/tui/roles.go`, `docs/cli.md`, `docs/tui.md`

## Goal

Agent to permissions already existed (`agentctl perms`), and role to agents too (`role show`, the TUI roles list). The missing direction was permission to agents: "who can write to this bucket, or delete this service account?" This PR adds it, as requested for Phase 2.

## Design

- **`agentctl who PERMISSION [-m MODULE] [--json]`** lists the roles whose saved spec grants the permission and, for each, the bound agents with binding expiry. `App.WhoHas` (`internal/app/who.go`) reads the workspace only, through `module.PermissionRefs`; built-in modules make no cloud calls, a plugin module runs its executable to list a role's permissions.
- **Matching** (`permMatches`, `wildMatch`): case-insensitive; `*` works on either side, so a role granting `s3:*` matches `s3:GetObject`, and the query `s3:Get*` matches a role granting `s3:GetObject`. No substring fallback.
- **Result type** `PermHolder`: `role`, `module`, `matched` ids, `agents` (never null), `error` for roles that could not be checked. Expired bindings are listed with `expired: true`, because the grant stays until `expire` runs.
- **`role show`** prints each binding's expiry; JSON `bindings[]` is `{agent, expires_at, expired, incomplete}`.
- **TUI:** `w` on the roles screen asks for a permission and shows who holds it (`internal/tui/who.go`); expanding a role (enter) lists bound agents with expiry above the spec.

## Items

- [x] 1. `WhoHas`, `PermHolder`, `HolderAgent`, `permMatches`, `wildMatch`: `internal/app/who.go`, tests in `who_test.go`.
- [x] 2. A way to list a plugin role's permissions with an error: `internal/module/capabilities.go` (added in this PR), tested in `external_test.go`.
- [x] 3. `who` command (`-m`, `--json`): `internal/cli/misc.go`, `internal/cli/who_test.go`.
- [x] 4. `role show` bindings with expiry and the JSON shape: `internal/cli/roles.go`.
- [x] 5. TUI `w` key, search form, results view: `internal/tui/who.go`, `roles.go`, `tui.go`; tests in `tui_test.go`.
- [x] 6. Docs: `docs/cli.md`, `docs/tui.md`, `docs/roadmap.md`, regenerated `docs/reference/agentctl_who.md`.
- [x] 7. Mutation check on `permMatches`, as stated in the PR.

## Out of scope

- Last-used data (`unused`, 0003) and live cloud queries: `who` answers from saved roles only.
- Matching two wildcard patterns against each other (see Follow-ups).

## Review and fixes

The review found no build breakers but two ways to get a wrong "nobody has this" answer. Fixed in `160916f` (PR branch commit):

1. A trusted plugin's `RolePermissions` returned nil on any plugin error (it has no error return), so `WhoHas` saw zero matches and skipped the role. A broken or slow plugin read as "no role grants X". Fix: plugin errors are reported as skipped with the real reason (`Error` on the holder).
2. When every candidate errored, the CLI printed "No role grants X." on stdout, exit 0, with the note only on stderr (a single truncated line in the TUI). Fix: "No role grants X (N role(s) skipped, see below)" with one line per skipped role on stdout.
3. An untrusted workspace plugin got "can't list its permissions offline" instead of the trust hint. Fix: reported with `agentctl module trust NAME`.
4. The docs said "no cloud calls", but plugins run their executable. Fix: reworded.
5. `role show --json` `bindings[].expiry` was human text that changes every call; `agents` serialised as null when empty. Fix: `{agent, expires_at, expired, incomplete}`, and `agents` is `[]`.
- Also fixed: incomplete bindings are flagged; the TUI search uses a sequence id so a stale result cannot clear a newer spinner; `w` is guarded against a busy state; the expanded role shows spec then agents.
- Not changed (reviewer nits): two-sided wildcard intersection; lower-casing for every module; pgup and pgdown in the results view.

## Verification

- `go test -race ./...`, vet for linux, windows, darwin, gofmt; the PR text also reports a mutation check on `permMatches`.
- Not verified: `who` against plugin modules beyond the unit and shell-script tests; large workspaces.

## Follow-ups

Confirmed still open in the current code:
- Two wildcards do not match each other: granted `s3:Get*` with query `s3:*Object` is a false negative (`wildMatch` is applied one side at a time in `permMatches`). It is documented as "the other taken literally".
- Lower-casing applies to every module, so case-sensitive ids (Kubernetes ClusterRole names) can give false positives such as `Admin` against `admin`.
- `internal/tui/who.go` has no pgup, pgdown, home or end.
