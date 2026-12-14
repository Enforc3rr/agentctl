# 0000: Phase 1 foundation

- **PR:** none (11 commits pushed directly to `main`, 2026-12-11, `68fd7b9` to `a470f03`)
- **Status:** merged (a470f03, 2026-12-11)
- **Area:** `internal/model`, `internal/workspace`, `internal/module`, `internal/modules/{aws,gcp,github,kubernetes}`, `internal/runtime`, `internal/app`, `internal/cli`, `internal/tui`, `internal/fakes`, `cmd/fakecloud`, `examples/modules`, `test/e2e.sh`, `.github/workflows`, `README.md`, `docs/`

## Goal

Build the first working agentctl: a Go CLI and TUI that lists AI agents, gives each its own sandbox, and manages each agent's AWS, GCP, GitHub and Kubernetes permissions as reusable roles. The team shares one encrypted workspace. Creating real cloud resources needs a plan and a confirmation first. Anyone can add a provider as a plugin. This plan is written after the fact from the commit history and the docs; there was no plan before the code.

## Design

- **Agents and roles are separate.** An agent (identity, runtime) and a role (a reusable permission bundle for one module) are joined by a binding. Deleting an agent removes its bindings; roles survive. Types are in `internal/model/model.go`: `State`, `Agent`, `Role`, `Binding`, `Orphan`, `AuditEntry`.
- **One encrypted state file.** The workspace is `agentctl.yaml` (config and team age public keys, safe to commit) plus `state.age` (YAML encrypted with age to every team key; agents, roles, bindings, orphans, secrets, audit log). Per-machine data lives in `.agentctl/` (gitignored). The private key is `~/.config/agentctl/identity.txt`. Code is in `internal/workspace/workspace.go`, with file locks in `lock_unix.go` and `lock_windows.go`. A database was deferred.
- **Modules are an interface.** `internal/module/module.go` defines `Module`: `ValidateRole`, `Catalog`, `Bind(dryRun)`, `Unbind(dryRun)`, `Credentials`, `Effective`. Bind returns a list of `Change` steps (create, update, delete, noop), so `bind` can show a plan and ask before applying. Plugins are executables named `agentctl-module-<name>` found in `<workspace>/modules/` or on `PATH`, speaking one JSON request and one JSON response per call (`internal/module/external.go`). A plugin cannot replace a built-in.
- **Short-lived credentials only.** AWS STS sessions, GCP access tokens, GitHub App installation tokens and Kubernetes TokenRequest tokens. They are written to `.agentctl/agents/<id>/credentials/` (`credentials.env`, `aws-credentials`, `kubeconfig`, ...) and refreshed with `agentctl refresh [--every]`. GitHub PAT auth is the exception.
- **Runtimes** (`internal/runtime/runtime.go`): `local` (detached process), `docker` (one container per agent through the docker CLI, `AGENTCTL_DOCKER` overrides the binary), `none` (agent runs elsewhere and uses `agentctl creds` or `agentctl run`). Docker was optional by decision, since agentctl must run anywhere.
- **Delete semantics.** `agent delete` and `unbind` ask each time: delete the cloud resources, or keep them as an `Orphan` that `bind --adopt ID` reuses or `orphan purge` removes.
- **No guardrails by default.** Instead every module exposes its full catalogue of grantable permissions (`agentctl catalog`, TUI catalogue tab).

## Items

Grouped by the commit that landed them.

Core (`68fd7b9`):
- [x] 1. Data model and name rules: `internal/model/model.go` (ids `ag_`, `ro_`, `bi_`, `or_`; agent names are lowercase letters, digits and dashes, up to 40).
- [x] 2. Encrypted workspace: load, save, recipients, lock, `revision` counter in `internal/workspace/workspace.go`.
- [x] 3. Module interface, plan steps and the external-plugin protocol: `internal/module/module.go`, `external.go`.
- [x] 4. Runtimes and process control: `internal/runtime/runtime.go`, `proc_unix.go`, `proc_windows.go`, `zombie_linux.go`.
- [x] 5. App layer and audit log: `internal/app/app.go` (create, bind, unbind, delete, creds, refresh, orphans, secrets, team).
- [x] 6. CLI: `internal/cli/{root,agents,roles,misc}.go` (`init`, `keygen`, `team`, `agent`, `role`, `bind`, `unbind`, `creds`, `run`, `refresh`, `orphan`, `secret`, `config`, `audit`, `perms`, `catalog`).

Modules, TUI, plugins, CI (`e1c2359`):
- [x] 7. AWS: IAM role per agent and role in any Organization account, managed and inline policies, action catalogue from `policies.js`, STS credentials (`internal/modules/aws/{aws,catalog,policy}.go`).
- [x] 8. GCP: service account per agent and role, project IAM bindings, impersonated access token (`internal/modules/gcp/gcp.go`).
- [x] 9. GitHub: App installation tokens limited to a role's repos and permissions, or a PAT, plus the permission list (`internal/modules/github/{github,permissions}.go`).
- [x] 10. Kubernetes: ServiceAccount, Role or ClusterRole reference, RoleBinding, TokenRequest kubeconfig (`internal/modules/kubernetes/kube.go`).
- [x] 11. Fakes for GCP, GitHub and Kubernetes APIs: `internal/fakes/`, served by `cmd/fakecloud`.
- [x] 12. TUI (Bubble Tea): agents list, per-provider detail tabs, catalogue search, audit, modals (`internal/tui/`).
- [x] 13. Plugin examples: `examples/modules/agentctl-module-echo` (Python) and `examples/modules/go-plugin`.
- [x] 14. CI (`.github/workflows/ci.yml`: test matrix on Linux, macOS, Windows, plus e2e), release (`release.yml`, `.goreleaser.yaml`), `Makefile`, `LICENSE`.

E2E, security, docs (`2ef8ff1`, `be1d6fc`, `d842f63`):
- [x] 15. `test/e2e.sh`: drives the real binary against `cmd/fakecloud` and a moto AWS emulator (9 sections).
- [x] 16. Plugin trust gate: workspace plugins never run until `agentctl module trust NAME` records their SHA-256 in `.agentctl/` (`internal/app/trust.go`).
- [x] 17. State rollback tripwires: `.agentctl/last-revision` and `.agentctl/recipients-hash` warn on a lower revision or a changed recipient list.
- [x] 18. Docs: `README.md`, `docs/concepts.md`, `runtimes.md`, `team-and-security.md`, `writing-a-module.md`, `getting-started.md`, `cli.md`, per-module pages, generated `docs/reference/` (`docs/gen/main.go`), `CONTRIBUTING.md`, blog draft.
- [x] 19. Fix menu choice parsing after the prompt text changed (`be1d6fc`), and a docs pass for newcomers (`d842f63`).

Review round 2 and CI fixes (`347e1fb`, `8484f1d`, `99a1929`, `3da21ed`, `062de1b`, `a470f03`): see Review and fixes.
- [x] 20. Resource names join agent and role with `--` and `model.ValidName` rejects `--`; every created resource carries an ownership tag or label.
- [x] 21. Local agents get an environment allowlist instead of the operator's environment (`internal/runtime/runtime.go`).
- [x] 22. Runtime validation, state validation (`State.Validate`), https-only endpoint guard (`internal/module/guard.go`), stale credential pruning.
- [x] 23. Windows and macOS fixes found by the first CI run.

## Out of scope

- Heartbeats and chat: Phase 2 (plans 0010 onward).
- A database for state (the encrypted file was the decision).
- Tests against real AWS, GCP, GitHub or Kubernetes accounts. GCP, GitHub and Kubernetes run against fakes; AWS runs against moto.
- A release tag; Docker and remote agents over the network.

## Review and fixes

An independent review (round 2) found 15 issues. Fixed in `347e1fb`:
- Resource names joined with a single `-` could collide: agent `a-b` with role `c` and agent `a` with role `b-c` produced the same IAM role, service account or RoleBinding, so one binding could take over or delete another's. Fixed with the `--` join and ownership tags and labels, which modules check before changing or deleting a resource.
- Local agents inherited the operator's environment, including `AGENTCTL_IDENTITY`, so an agent could read the team key. Fixed with the allowlist in the runtime docs (`PATH`, `HOME`, `LC_*`, ...); only `AGENTCTL_` names the module sets pass.
- A forged runtime handle in state could make stop signal pid -1 or 1. Runtime handles are validated, and stop never signals pid 1 or below.
- Plain-http endpoints sent credentials in clear; endpoints must be https except loopback.
- Other fixes: PAT secret isolation, AWS trust-policy sync, rollback and recipient tripwires, credential files of unbound roles removed on refresh.

A verifier then found regressions, fixed in `99a1929`: legacy Kubernetes ServiceAccounts without the new labels could not be managed; the Windows env allowlist missed `Path` because of case; credential pruning ran after a failed issue and deleted a failed role's credentials; the AWS endpoint guard was missing.

Tester fixes in the first rounds: a partly applied bind left untracked cloud resources (now an `Incomplete` binding); Docker status case bug; pid reuse (a handle is `pid:starttime`); dotenv injection through values; Docker non-root credential permissions; `docker.env` deleted after start.

CI (`3da21ed`, `062de1b`, `a470f03`) found what the Linux box hid: on macOS a stopped local agent stayed a zombie of the parent, so stop waited 5 s (fixed by reaping in-process with `go cmd.Wait()`); on Windows plugin discovery checked Unix exec bits so no plugin was found (Windows plugins must be `.exe`; shell-script plugin tests skip there); the e2e flaked on a Docker Hub 504 (pull with retry). Changing the menu text broke choice parsing (`keep:` was not `keep`), fixed with `choiceKey()`.

## Verification

- Unit tests with `-race` in every package, fakes for three clouds, LocalStack-style AWS tests (`localstack_test.go`).
- `test/e2e.sh`, 9 sections: workspace and team, module config, agents, roles and bind, permissions and credentials and sandboxes, delete and orphans, audit, non-interactive safety, TUI. LocalStack now needs an auth token, so the e2e uses `motoserver/moto`.
- CI green on Linux, macOS and Windows after the three fixes above.
- Not verified: any real cloud account; Docker on macOS and Windows runners (e2e runs on Linux).

## Follow-ups

Done later: catalogue validation and expiry (0001), drift check and doctor (0002), plugin capabilities (0004). Still open: no state signing (documented in `docs/team-and-security.md`); local agents run as the operator's OS user and can read other agents' credential folders (use Docker).
