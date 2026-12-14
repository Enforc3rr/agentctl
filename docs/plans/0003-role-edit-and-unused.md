# 0003: role add/remove, TUI add-to-role and agentctl unused

- **PR:** #3 (branch `feat/unused-report-and-role-edit`)
- **Status:** merged (3569384, 2026-12-12)
- **Area:** `internal/module`, `internal/modules/*/edit.go`, `internal/modules/aws/usage.go`, `internal/app`, `internal/cli`, `internal/tui`, `docs/cli.md`, `docs/tui.md`, `docs/modules/aws.md`

## Goal

Changing one permission meant rewriting the role's whole spec with `--set`. The catalogue showed what can be granted but could not grant it. And nobody could tell which of an agent's permissions it actually used, so roles only grew. This PR adds `role add` and `role remove`, an add-to-role action in the TUI catalogue, and `agentctl unused`, which reports unused permissions and suggests removals.

## Design

- **`module.PermissionEditor`** (optional): `AddPermissions(spec, ids)` and `RemovePermissions(spec, ids)` return a new spec. AWS: `service:Action` goes to `actions`, policy ARNs to `managed_policies`. GCP: `roles`. GitHub: `permissions` (adding `contents:write` replaces `contents:read`). Kubernetes: `cluster_role`. Shared helpers `AddToList`, `RemoveFromList`, `CopySpec` are in `internal/module/module.go`.
- **`App.EditRolePermissions`** edits, validates with the module's `ValidateRole`, saves and audits as `role.update +a,-b` in one `WS.Update`. New ids get the did-you-mean check (`--no-check` skips); removing an id that is not there is an error.
- **`module.UsageReporter`** (optional) and `App.UnusedPermissions` (`internal/app/unused.go`). AWS calls `GenerateServiceLastAccessedDetails` (ACTION_LEVEL), then polls `GetServiceLastAccessedDetails` every 1 s up to 60 s, following the marker. GCP (IAM Recommender), GitHub and Kubernetes report "not supported".
- **CLI:** `agentctl role add ROLE PERM...`, `agentctl role remove ROLE PERM...`, `agentctl unused AGENT [--since 90d]`. **TUI:** `enter` on a catalogue permission opens a role picker for that module, then adds it ("run sync to apply to N bound agents").

## Items

- [x] 1. `PermissionEditor`, `UsageReporter`, `Usage` types and list helpers in `internal/module/module.go`.
- [x] 2. Editors: `internal/modules/aws/edit.go`, `gcp/edit.go`, `github/edit.go`, `kubernetes/edit.go`, each with `edit_test.go`.
- [x] 3. `App.EditRolePermissions` in `internal/app/app.go`; tests in `internal/app/edit_test.go`.
- [x] 4. `role add` and `role remove` commands in `internal/cli/roles.go`; plugins get a clear "use role update" error.
- [x] 5. AWS usage: `internal/modules/aws/usage.go`, stub-client tests for polling, a failed job, timeout, cancel.
- [x] 6. `App.UnusedPermissions` and `suggestRemovals` in `internal/app/unused.go`; `unused` command in `internal/cli/unused.go`.
- [x] 7. TUI: role picker in `internal/tui/catalog.go`, `modal.go`; two tests in `tui_test.go`.
- [x] 8. e2e section 4: add and remove round trip on every module, `sync --check` stays clean; `unused` asserts only that moto's 500 is reported per binding and the exit code is 0.
- [x] 9. Docs: `docs/cli.md`, `docs/tui.md`, `docs/modules/aws.md` (IAM permissions the operator needs), `docs/writing-a-module.md`, reference pages `agentctl_role_add.md`, `agentctl_role_remove.md`, `agentctl_unused.md`.

## Out of scope

- Plugins taking part in these features (0004).
- Last-used data for GCP, GitHub and Kubernetes.
- Applying the edit to the cloud: `role add` changes the role; `sync` applies it to bound agents.

## Review and fixes

The review requested changes. Fixed in `d7c2026` (PR branch commit):

1. Blocker: Kubernetes `role add` and `role remove` could never succeed. `parseSpec` requires exactly one of `cluster_role` or `rules`, and `EditRolePermissions` validates before saving. `role remove kube-view view` left neither key; `role add` on a rules role set both. The unit test passed because it built an invalid spec and never called `ValidateRole`, and the e2e only asserted a failure. Fix: a Kubernetes role binds exactly one ClusterRole, so `add` replaces it, removing the only one is refused ("delete the role instead"), and a role with inline `rules` points to `role update`. The editor test now runs `ValidateRole` on every result; the e2e replaces and restores the `cluster_role` on a bound role.
2. AWS actions are case-insensitive but the editors were not: adding `S3:GetObject` to a role with `s3:GetObject` stored both, and removing `S3:GetObject` failed. Fix: `strings.EqualFold` in add and remove, keeping the existing spelling. Managed-policy ARNs stay case-sensitive.
3. `unused` reported every permission of a young binding as unused and suggested removing all of them, because last-accessed data only covers the time the role existed. Fix: no suggestion when the binding is younger than `--since`; a warning when `--since` is over the 400-day tracking window.
4. The suggestion could be the whole role, and the command then failed with "set at least one of ...". Fix: when everything is unused the report suggests `agentctl unbind` instead of emptying a possibly shared role; unused grants no spec id covers (managed policies) get a note; the suggestion line says `role remove` affects every bound agent.
- Nit fixed: a no-op `role add` is neither saved nor audited.
- Left open at merge: GitHub PAT roles accepted ignored `permissions` (fixed in 0006); no pagination test for the AWS marker; the role picker did not scroll past nine roles (fixed in 0005); bindings are processed one after another, so N bindings can take N times 60 s.

## Verification

- Unit tests per module editor, AWS usage with a stub IAM client, app and CLI tests, two TUI tests; e2e round trip. `go test -race ./...` and `make e2e` passed locally.
- Not verified: AWS `unused` against real AWS. moto does not implement the two last-accessed APIs (it returns 500), so only the stub proves the polling and parsing.

## Follow-ups

- Still open: no test for the AWS `IsTruncated` and `Marker` pagination path (`internal/modules/aws/usage.go` follows the marker, but only when both are set); bindings are still processed sequentially in `App.UnusedPermissions`.
