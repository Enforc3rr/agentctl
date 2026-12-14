# 0007: role update --set keeps sibling keys; audit records changed keys

- **PR:** #7 (branch `set-merge`)
- **Status:** merged (53381f1, 2026-12-12)
- **Area:** `internal/cli/roles.go`, `internal/cli/root.go`, `internal/cli/misc.go`, `internal/app/app.go`, `docs/cli.md`

## Goal

A bug the reviewer of 0006 found: `agentctl role update ROLE --set permissions.issues=write` replaced the whole `permissions` map with `{issues: write}` and silently dropped every other permission. Separately, `role.update` audit entries had an empty detail, so a change such as `--unset pat_secret` left no trace in a log the whole team shares.

## Design

- `--set` pairs now apply in place on the existing spec through `applySets` (`internal/cli/root.go`), shared with `readSpec`. Before, `--set` built a separate spec and copied its top-level keys over the role's. A dotted key now changes one entry. `--spec-file` still replaces the whole spec, then `--set` applies on top; sets run first, then `--unset`. `role create` is unchanged (it calls `applySets` on a fresh map).
- `UpdateRole` writes the audit detail with `specDiff` (`internal/app/app.go`): changed top-level keys as `+added`, `-removed`, `~changed`, plus `description` when it changed. Keys only, never values, because the audit log is shared and values can be long or secret. Keys are sorted, and equality is compared as JSON.

## Items

- [x] 1. Extract `applySets` and apply it to the loaded spec in `roleUpdateCmd` (`internal/cli/roles.go`, `internal/cli/root.go`).
- [x] 2. `specDiff` and the audit detail in `App.UpdateRole` (`internal/app/app.go`).
- [x] 3. Error when a dotted `--set` or `config set modules.X.a.b` passes through an existing non-map value (`internal/cli/misc.go`, `root.go`).
- [x] 4. `app.ErrNoChange`: a no-op `role update` saves nothing and audits nothing; the CLI prints "already has that: nothing changed".
- [x] 5. Docs: `docs/cli.md`.
- [x] 6. Tests: `TestRoleUpdateDottedSetKeepsSiblings` (fails on main with `missing "a: 1"`; also `--set` and `--unset` on siblings in one command and the audit diff), `TestSpecDiff` (+, -, ~, ordering, unchanged), `TestRoleUpdateDottedSetThroughScalarAndNoOp`.

## Out of scope

- A deep merge for `--spec-file` (it still replaces the spec).
- Concurrent edit handling (see Follow-ups).

## Review and fixes

The review found no blockers and checked plain, dotted, `--spec-file` and `--unset` combinations, and that `specDiff` logs key names only. Fixed in the follow-up commit:

1. A dotted `--set` through a scalar silently replaced it: `--set owner.x=1` turned `owner: acme` into `owner: {x: 1}`, and the GitHub module accepted the result. With the new "keeps siblings" wording users would expect a conflict. Fix: an error ("owner is acme, not a map: set it as a whole"), also for `config set`.
2. A no-op update still wrote a `role.update` row with an empty detail (five of them in the reviewer's run). Fix: `ErrNoChange`, no save, no audit.
3. A doc table cell lacked punctuation.
- Not changed: `setPath` only descends into `map[string]any`, so a hand-built un-normalized `map[any]any` would lose siblings (cannot happen with specs agentctl wrote, since `NormalizeSpec` runs on create); the CLI computes the new spec from a snapshot and `UpdateRole` diffs against the freshly loaded spec, so with two writers the last one wins, as on main.

## Verification

- `go test -race ./...`, vet for linux and windows, gofmt.
- The reviewer ran the built binary in a throwaway workspace with the GitHub module.
- Not verified: a concurrent `role update` from two machines.

## Follow-ups

- Open: last-writer-wins on `role update` when two people edit the same role between snapshot and save. Same behaviour as before this PR.
