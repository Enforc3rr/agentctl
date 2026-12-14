# 0002: sync --check drift detection and agentctl doctor

- **PR:** #2 (branch `feat/drift-check-and-doctor`)
- **Status:** merged (0b5e0c7, 2026-12-11)
- **Area:** `internal/cli`, `internal/app`, `internal/module`, `internal/modules/*`, `internal/fakes`, `docs/cli.md`, `docs/writing-a-module.md`

## Goal

Cloud state can drift from what the workspace says (someone edits an IAM role by hand, a role spec changes and nobody syncs). Nothing reported that, and a broken setup (expired credentials, missing key, Docker down) only showed up when a command failed. This PR adds a read-only drift check that can gate CI or cron, and a `doctor` command that checks the setup.

## Design

- **`agentctl sync --check`** (`internal/cli/sync_check.go`) plans every binding with `PlanBind` (a dry-run `Bind`) and applies nothing. Each binding is `in_sync`, `drift`, `expired`, `incomplete` or `error`. Exit code 0 when everything is in sync, 2 on drift (expired and incomplete count), 1 on errors; errors win. Filters `--agent` and `--role`, and `--json`. `sync` itself also gained `--agent`.
- **`cli.ExitError`** (`internal/cli/exit.go`) carries an exit code and prints no extra `error:` line when its message is empty.
- **`agentctl doctor`** (`internal/cli/doctor.go`) prints one line per check: `ok`, `warn`, `fail`, `info` or `skip`, with a fix hint. Checks: identity file and its mode; workspace decrypts, you are a recipient, `.agentctl/` is gitignored, expired or incomplete bindings, orphans; each configured module; Docker if an agent uses it; local agents' commands exist. Exit 1 if any check fails.
- **`module.Checker`** (optional interface, `Check(env) (detail, error)`): AWS STS `GetCallerIdentity`, GCP `getIamPolicy` on the project, GitHub `GET /app`, Kubernetes a call to the API server. Probes run concurrently with a 10 s timeout (`withTimeout`).
- Untrusted workspace plugins are reported, never executed.

## Items

- [x] 1. `module.Checker` interface in `internal/module/module.go`.
- [x] 2. Implement `Check` in `aws.go`, `gcp.go`, `github.go`, `kube.go`; extend `internal/fakes/github.go` and `kube.go` so they can answer.
- [x] 3. `ExitError` in `internal/cli/exit.go`; handle it in `root.go` and `misc.go`.
- [x] 4. `runSyncCheck` and the status classification in `internal/cli/sync_check.go`; `--agent`, `--role`, `--json` flags.
- [x] 5. `doctor` command with identity, workspace, module, runtime checks and concurrent probes in `internal/cli/doctor.go`; `trust.go` exposes what doctor needs.
- [x] 6. Tests: `sync_check_test.go` (every status, exit codes, JSON, filters), `doctor_test.go` (healthy, warn, fail, untrusted), `Check` tests per module.
- [x] 7. e2e: `doctor` exits 0 against fakecloud and moto; a `role update` makes `sync --check` exit 2 and `sync -y` clears it.
- [x] 8. Docs: `docs/cli.md`, `docs/getting-started.md`, `docs/writing-a-module.md`, `docs/roadmap.md`, regenerated reference (`agentctl_doctor.md`, `agentctl_sync.md`).

## Out of scope

- Plugin support for `doctor` (added in 0004 through the `check` capability).
- Fixing drift automatically: `sync -y` does that and is unchanged.

## Review and fixes

The review approved with fixes. It confirmed `sync --check` is read-only for the four built-ins (every write sits behind `!dryRun`). Fixed in `92559a6` (PR branch commit):

1. Kubernetes `Check` called `GET /version`, which `system:unauthenticated` can read by default. A revoked or wrong token still returned 200, so doctor said `ok` and `bind` then failed with 401. Fix: follow `/version` with a SelfSubjectAccessReview. The fake serves `/version` without auth like a real cluster, and a test shows the review catches the bad token.
2. `sync --check` exited 0 and printed "Everything is in sync" when bindings were expired. A nightly `sync --check || mail` would stay silent while an expired agent kept its IAM role. Fix: expired counts as drift (exit 2).
3. A mistyped `--agent` or `--role` printed "Nothing to check" and exited 0, so `--agent indexr` in CI was always green. Fix: an unknown name is an error (exit 1).
4. For a plugin, a dry-run plan is only as read-only as the plugin: one that ignores `dry_run` would change the cloud. Fix: the docs say so.
5. doctor skipped a built-in module with roles but no `modules.<name>` block (default credential chain, PAT-only GitHub). Fix: it probes built-in modules used by roles too.

Left open at merge: a Ctrl-C is reported as "timed out after 10s"; a plugin `info` process outlives the probe timeout; module error text is not redacted (no path putting tokens in it was found); `sync --check` decrypts state once per binding.

## Verification

- Unit tests as above, `go test -race ./...`, `make e2e` locally.
- `Check` runs against the GCP, GitHub and Kubernetes fakes and moto only. Not verified against real clouds.

## Follow-ups

Checked against the current code:
- Still open: `withTimeout` in `internal/cli/doctor.go` returns "timed out after ..." for any context end, including Ctrl-C.
- The plugin `info` process: capped at 30 s since 0006, but still not tied to the caller's context.
- Error text is still not redacted; per-binding decrypt cost in `sync --check` unchanged (not re-checked in detail).
