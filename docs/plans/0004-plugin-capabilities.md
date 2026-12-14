# 0004: Plugin capabilities

- **PR:** #4 (branch `plugin-capabilities`)
- **Status:** merged (1ce3ffa, 2026-12-12)
- **Area:** `internal/module`, `internal/app`, `internal/cli`, `examples/modules`, `docs/writing-a-module.md`, `docs/cli.md`

## Goal

Plugins could only take part in the core protocol (`info`, `validate`, `catalog`, `bind`, `unbind`, `credentials`, `effective`). The features added in 0001 to 0003 (doctor credential checks, the permission-name check, `role add` and `role remove`, `unused`) worked for built-in modules only. This PR lets a plugin opt in to each one without breaking existing plugins.

## Design

A plugin lists `capabilities` in its `info` answer. It is additive within protocol v1: a plugin that lists none is never sent a new method.

| capability | method | enables |
|---|---|---|
| `check` | `check` returns `{"detail"}` | `agentctl doctor` credential check |
| `permissions` | `permissions` returns `{"ids"}` | permission-name check on role create, update and add |
| `edit` | `add_permissions`, `remove_permissions` return `{"spec"}` | `role add`, `role remove`, TUI add-to-role |
| `usage` | `usage` returns `{"usage"}` | `agentctl unused` |

- `module.AsChecker`, `AsPermissionRefs`, `AsPermissionEditor`, `AsUsageReporter` (`internal/module/capabilities.go`) replace plain type assertions in host code. `*External` deliberately implements none of the four interfaces; small adapters (`extChecker`, `extRefs`, `extEditor`, `extUsage`) are returned only for declared capabilities. Untrusted plugins are a different type and never run.
- `permissions` and the edit methods are pure functions of the request: they get no secrets and an empty config. Only `check` and `usage` get secrets.
- `agentctl module info NAME` ends with a `Supports:` line and `--json` lists `capabilities`.

## Items

- [x] 1. `internal/module/capabilities.go`: `HasCapability`, the `As*` helpers, the four adapters, `Capabilities(m)`.
- [x] 2. `internal/module/external.go`: `info` parsing of `capabilities`; `module.go` interface doc updates.
- [x] 3. Switch the callers to the helpers: `internal/app/app.go`, `permcheck.go`, `unused.go`, `trust.go`, `internal/cli/doctor.go`, `roles.go`.
- [x] 4. Doctor: the capability lookup (which runs the plugin's `info`) happens inside the 10 s probe timeout.
- [x] 5. `module info` prints `Supports: ...` (`internal/cli/misc.go`).
- [x] 6. Examples: the Python echo plugin implements all four; the Go example implements `check` and `permissions`.
- [x] 7. Docs: `docs/writing-a-module.md` (capabilities, "Optional methods" with JSON), `docs/cli.md`.
- [x] 8. Tests: `internal/module/external_test.go` (shell-script plugins: no-capability plugins only get `info`, each adapter round-trips, errors propagate, empty spec and nil usage are errors, input spec not mutated); `internal/cli/plugin_caps_test.go` (role add and remove, typo suggestion, doctor detail, Supports line; skipped on Windows or without python3).
- [x] 9. e2e: the plugin round trip (add, typo suggestion, remove, absent-id error), doctor `check` detail, `unused` with the echo plugin.

## Out of scope

- A new protocol version; plugin `info` honouring the caller's context (see Follow-ups).
- Letting plugins replace built-ins.

## Review and fixes

The review found no blockers. Fixed in the follow-up commit:

1. No-op detection used `reflect.DeepEqual(next, r.Spec)`. A plugin's result goes through JSON, so ints return as `float64` and `[]string` as `[]any`. With a spec holding `n: 3`, `role add br x` printed "Added 1 permission(s)", exited 0 and saved and audited a no-op. Fix: compare as JSON (`sameSpec`); the regression test `TestPluginNoOpWithNumbersAndInfoOnce` fails without it.
2. `App.Module` rebuilt a fresh `*External` per call, so the `info` cache never survived: one `role add` started the plugin 9 times (3 `info`, 2 `add_permissions`, 2 `permissions`, `catalog`, `validate`). Fix: `App` caches trusted plugin modules by path, size and mtime, so `info` runs once per command or TUI session; `External.Info` is mutex-guarded and does not cache a failed answer. `add_permissions` still runs twice per `role add` (once for the catalogue check), so the docs now require `permissions` and the edit methods to be pure.
3. A failed `info` (timeout, crash) was treated as "no capabilities", so `role add` said "use role update" and the catalogue check silently vanished. Fix: the messages name the untrusted plugin or the `info` error (`TestPluginWithoutEditExplainsWhy`).
4. `info` ignores the caller's context (5-minute cap). Not changed: doctor and the role check already return to the user, and the CLI exits.
- Nits fixed: `module info` on an untrusted plugin prints "Supports: unknown until trusted (agentctl module trust NAME)" and runs nothing; `role add` on one returns the trust error; stale comments; the docs say `--json` `capabilities` is what agentctl will use, not the raw declaration.
- CI: the first e2e run failed because it asserted that plugin roles refuse `role add`, which this PR changes; the script was updated.

## Verification

- `go test -race ./...`, `go vet` for linux, windows, darwin, gofmt, `make e2e`.
- Manual smoke with the built binary: trust echo, role create and add (typo rejected, no-op detected), remove, doctor line, bind, `unused`.
- Not verified: a plugin on Windows (shell and Python plugin tests skip there); a plugin doing real network work in `check` or `usage`.

## Follow-ups

- Still open: `External.Info` ignores the caller's context. Since 0006 it has a 30 s timeout and the process is killed (2 s `WaitDelay`), so it is bounded but not cancellable.
