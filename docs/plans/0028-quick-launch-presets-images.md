# Launch: permission presets and Docker agent images

- **PR:** #28 (branch `quick-launch`)
- **Status:** in progress
- **Area:** `internal/app` (presets, images, docker listener), `internal/images`, `internal/cli`, `internal/tui/launch.go`, `test/e2e.sh`, `docs/managed-agents.md`, `docs/tui.md`, `examples/docker`

## Goal

"Could we start a specific agent service inside of my docker container, for example from the TUI start codex with AWS read-all permissions." In one pass, from the launch screen (`L`) or the CLI, pick kind codex, runtime docker and the preset "AWS: read everything", and get a running Codex in a container whose AWS calls work with read-only access. The same works for claude-code and byok.

## Design

- **Presets** (`internal/app/presets.go`): a preset is a named role spec for one module, shipped in code: `aws-read-all` (ReadOnlyAccess), `aws-view-only` (ViewOnlyAccess), `gcp-viewer` (roles/viewer), `github-read-contents` (contents+metadata read, needs `repositories`), `k8s-view` (built-in `view` ClusterRole, needs `namespace`). `EnsurePreset` creates the role (named after the preset, plus the parameter for github/k8s) or reuses an existing role with an identical spec, and refuses to touch a same-named role with a different spec. The module must have config (`PresetReady`), else the error points at Settings (S) and `agentctl config set`. ReadOnlyAccess carries a plain warning: it can read data (S3 objects, secrets metadata, logs), not only metadata. Binding still goes through the normal plan and confirm.
- **Launch**: `LaunchOpts.Presets` and `PresetParams`; presets are resolved after every other check and before the agent is created. CLI: `launch --preset ID` (repeatable), `--preset-param key=value`, and `agentctl role presets` (with `--json`).
- **Images** (`internal/images`, embedded Dockerfiles; `examples/docker/*/Dockerfile` are kept identical by a test): `agentctl image build codex|claude-code` runs `docker build` (docker CLI via exec, no shell) into `agentctl/codex:local` / `agentctl/claude-code:local`, streaming output. Base image pinned by digest, npm packages by version. Non-root `node` user stays. `ManagedImage` defaults docker claude-code/codex to those tags; a missing image gives an error naming `agentctl image build`. The TUI offers "build it now" with streamed progress.
- **Credentials in the container**: modules write `${AGENTCTL_CREDENTIALS_DIR}/...`; the docker runtime expands it to `/run/agentctl`, the folder is a read-only directory mount, and files are replaced by atomic rename, so a host refresh is visible. Checked for real in e2e, not assumed.
- **Docker listener** (`App.EnableDockerListener`): if `control.listen` is empty the launch form offers to set it to the docker bridge gateway address (`docker network inspect bridge`) on port 7443, only when that address can be bound on this host (Linux); otherwise it falls back to `:7443` with a firewall warning (Docker Desktop). Then offers the built-in serve restart.

## Items

- [ ] 1. This plan and the index row.
- [ ] 2. Presets in `internal/app` with tests; `launch --preset`, `role presets`.
- [ ] 3. Embedded Dockerfiles, `agentctl image build`, default image tags.
- [ ] 4. Docker listener helper.
- [ ] 5. TUI launch form: presets, image, build-now, enable listener.
- [ ] 6. e2e section: fake codex in docker with moto AWS.
- [ ] 7. Docs: managed-agents walkthrough, tui.md, examples/docker/README.md, generated reference, codemap.

## Out of scope

Credentials for agents on other machines (PR #29; `internal/control` delivery is untouched). Publishing images to a registry.

## Review and fixes

(none yet)

## Verification

(filled in at the end)

## Follow-ups

- The real codex and claude-code CLIs are not run here; their flags follow the docs (see `internal/agentrun/codex.go`).
