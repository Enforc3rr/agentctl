# Launch: permission presets and Docker agent images

- **PR:** #28 (branch `quick-launch`)
- **Status:** merged (2026-12-15)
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

- [x] 1. This plan and the index row.
- [x] 2. Presets in `internal/app` with tests; `launch --preset`, `role presets`.
- [x] 3. Embedded Dockerfiles, `agentctl image build`, default image tags.
- [x] 4. Docker listener helper.
- [x] 5. TUI launch form: presets, image, build-now, enable listener.
- [x] 6. e2e section: fake codex in docker with moto AWS.
- [x] 7. Docs: managed-agents walkthrough, tui.md, examples/docker/README.md, generated reference, codemap.

## Out of scope

Credentials for agents on other machines (PR #29; `internal/control` delivery is untouched). Publishing images to a registry.

## Review and fixes

- The first e2e run showed `agent delete` refusing an agent that still has IAM resources; the script now deletes with `--delete-resources` before relaunching, which also proves the preset role is reused afterwards.
- Existing tests expected claude-code/codex in docker to need `--image`; they now default to the local tag and the error moved to "not built".
- Review round (no blockers): (1) the ReadOnlyAccess warning missed that it reads Lambda environment variables, SSM parameters and CloudFormation outputs, which are often secrets; it now names them, and aws-view-only is described as mostly metadata, not metadata only. (2) A misspelt `--preset-param` (`namespaces=prod`) was ignored and k8s-view fell back to `default`; unknown or unused keys are now an error listing the valid ones. (3) Any local image tagged `agentctl/codex:local` was trusted; built images now carry `io.agentctl.built-by` and `io.agentctl.dockerfile-sha256` and `CheckImage` refuses a missing or mismatching one, telling the user to rebuild or pass `--image`. A missing image is found by `docker image inspect` failing while the daemon answers, not by its message text (podman or a localised daemon words it differently). (4) The listener now binds the address `--add-host host-gateway` really gives a container (read from a throwaway container's /etc/hosts, else the bridge gateway); the docs say any container on the default bridge can reach it, so the token and TLS are the protection. (5) e2e writes to `/run/agentctl` inside the container and expects failure. (6) Role names sort and dedupe the parameter and add a short hash when it was truncated or sanitised; the preset spec sorts repositories too; the e2e cleanup is one function; the stale comment in images.go is gone.
- CI round: (1) e2e section 12 on GitHub's plain bridge: the fake codex called STS at `AWS_ENDPOINT_URL`, the shared moto's host loopback, which is the container's own loopback there, so the ARN was empty (my SKIP only tested reaching serve, not moto). The section now starts its own moto, published on 127.0.0.1 for the host (the AWS module refuses plain http to other hosts) and reached by the container at the moto container's bridge IP, baked into the fake image as `E2E_STS_URL`; the skip check tests both serve and moto. Checked a bridge container reaching that IP by hand; the full chat path on a bridge needs a host where containers reach serve, so locally it ran with `AGENTCTL_E2E_HOSTNET=1`. (2, 3) The fake docker and fake codex tests are shell scripts: skipped on Windows like the other fake-binary tests. (4) A Windows checkout can give CRLF Dockerfiles, which would break `docker build` line continuations and change the label hash: `images.Dockerfile` now returns LF-only bytes (build, hash and the pin test all use that), and `.gitattributes` keeps the files LF.
- Finding, not fixed: `modules.aws.endpoint` (an emulator on the host's 127.0.0.1) reaches the container unchanged as `AWS_ENDPOINT_URL`, so a bridge-network container cannot use it. Real AWS is unaffected. The e2e runs that part with `AGENTCTL_E2E_HOSTNET=1` and skips it otherwise. Documented in managed-agents.md.

## Verification

- Unit tests: presets (create, reuse, conflicting role, unconfigured module, parameters, nothing created on error), the docker listener plan, embedded Dockerfiles equal the examples and are pinned, TUI launch (preset module missing, missing parameter, warning then role created and bind error path, listener offer, build now, failed build).
- e2e section 12 against moto and a fake codex image, with and without `AGENTCTL_E2E_HOSTNET=1`: launch with `--preset aws-read-all`; the IAM role has ReadOnlyAccess attached; inside the container `AWS_SHARED_CREDENTIALS_FILE=/run/agentctl/aws-credentials`; the fake codex called STS GetCallerIdentity on moto with the key from that file and got the agent's assumed-role ARN, not the operator; a host `agentctl refresh` changed the file in the running container; second launch reuses the role. On the plain bridge only the path and file checks run (the container cannot reach moto on the host's loopback).
- `agentctl image build codex` really built (pinned digest, codex-cli 0.177.4, runs as `node`). claude-code image: same Dockerfile shape, built in the second smoke below.
- Not verified: real Codex or Claude CLIs, real AWS (moto does not enforce IAM, so read-only is checked as "policy attached", not as a denied write), Docker Desktop (bridge fallback is unit-tested only), GCP/GitHub/Kubernetes presets (spec shape only).

## Follow-ups

- The real codex and claude-code CLIs are not run here; their flags follow the docs (see `internal/agentrun/codex.go`).
