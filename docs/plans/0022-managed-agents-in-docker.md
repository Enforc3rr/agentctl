# 0022: Managed agents in Docker

- **PR:** #22 (branch `docker-managed`)
- **Status:** in progress
- **Area:** `internal/runtime` (docker args, agent binary selection and download), `internal/app` (start, preflight, key file), `internal/agentrun` (key file), `internal/model/managed.go`, `internal/cli` (`launch`, `agent start`, `doctor`, `config set`), `internal/tui/detail.go`, `test/e2e.sh`, `docs/managed-agents.md`, `docs/runtimes.md`, `examples/docker`

## Goal

Phase 3 part 2. Managed agents (Claude Code, Codex, BYOK) have always run as the operator's OS user, so "full" access meant the operator's whole account (plans 0014 and 0015 call this the "same OS user" gap). This lets them run in a Docker container, with `agentctl agent-run` supervising inside it and only a few mounts visible. It uses the TLS listener from 0021 to clock in and chat.

## Design

1. **Allowed, but only with the listener.** `model.ValidateManaged` accepts runtime `docker`. `App.PreflightManaged` (used by `launch` before anything is created, and by `StartAgent`) fails early when `control.listen` is not set in `.agentctl/control.json`, with the `config set control.listen` hint, because a containerised supervisor cannot be chatted with otherwise.
2. **The supervisor runs in the container.** The command is `/opt/agentctl/agentctl agent-run ID` (`runtime.ContainerBinary`). The binary comes from `runtime.BinarySelector.Select(arch)`, in this order: the override (`--agentctl-binary PATH` on `launch` and `agent start`, or config `runtime.agentctl_binary`; must be a Linux ELF of the container's architecture); the running executable when the host is Linux and its arch matches (bind-mounted read-only, symlinks resolved); a cached release download of the running version (`GitHubFetcher`, behind the `Fetcher` interface: fetches `agentctl_VER_linux_ARCH.tar.gz` and `checksums.txt` from the GitHub release, verifies the SHA-256 like `install.sh`, caches under `$AGENTCTL_CACHE_DIR` or the user cache dir); otherwise an error. A `dev` build that is not Linux-matching fails naming `--agentctl-binary` and `runtime.agentctl_binary`. The container architecture is `docker image inspect --format {{.Architecture}}`, falling back to the daemon's.
3. **Mounts, and nothing else.** `AGENT_DIR` (the per-agent folder, with `managed.json`, session and history files, the default `work` folder and a `home` folder) read-write at `/agentctl/agents/ID`; the credentials folder read-only at `/run/agentctl` and again read-only over `/agentctl/agents/ID/credentials`, so the read-write agent mount does not let the agent rewrite its own credentials; the agent binary read-only; a custom workdir read-write at `/work` (the default workdir is inside the agent folder and needs no mount). The container's working directory is the workdir. Never the workspace, `.agentctl`, the identity or `$HOME` (`checkManagedWorkdir` already refuses a workdir that contains or sits inside `.agentctl`). `HOME` is `/agentctl/agents/ID/home`, so CLIs have a writable home. On Linux the container runs as the host `uid:gid` (`--user`), so files in the workdir stay owned by the operator; the existing docker runtime sets no user and makes credential files 0644 for that reason, and the key file stays 0600 because the uid matches. On macOS and Windows no `--user` is given (Docker Desktop maps ownership). `--security-opt no-new-privileges` is added for managed containers. Host paths with a colon are refused (the `-v` syntax cannot carry them).
4. **Provider key as a file.** The key never goes in the container env (`docker inspect` shows env). `StartAgent` writes it to `credentials/llm-key` (`agentrun.KeyFile`, mode 0600) and passes `AGENTCTL_LLM_KEY_FILE=/run/agentctl/llm-key`. `agent-run` reads the file; byok uses it as `APIKey`, claude-code and codex get `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` and `CODEX_API_KEY` in the child's environment (as in local mode). The credentials cleanup keeps the file, `StopAgent` removes the whole folder, and a failed start removes it. claude-code and codex in Docker need a stored key (anthropic or openai): the operator's host login (`~/.claude`, `~/.codex`) is not mounted, and the error says so.
5. **Images.** byok defaults to `runtime.docker_image` (alpine; it only needs `sh`). claude-code and codex require `--image`; the error points at `examples/docker/claude-code` and `examples/docker/codex` (node slim, the CLI from npm, a non-root user). Images are not built in CI.
6. **Access levels.** Flags unchanged. Docs explain that in Docker, `full` is contained: commands run as the container user and only the mounts are visible. byok keeps its workdir confinement.
7. **Lifecycle.** `Docker.Stop` is now `docker stop -t 10` then `docker rm -f` (for every docker agent), so the supervisor's SIGTERM handling runs. The token file is in the mount, so rotation works unchanged. `agent show` and the TUI detail show runtime and image (the TUI managed line was missing the image). `doctor` adds `managed docker`: docker availability and the binary source (override, executable, or "needs download / --agentctl-binary").

## Items

- [x] 0. This plan.
- [x] 1. `internal/runtime`: `ManagedMounts` in `Spec`, args builder, `Stop` with timeout, `ImageArch`.
- [x] 2. `internal/runtime/agentbin.go`: `BinarySelector`, ELF check, `Fetcher`, `GitHubFetcher`, tests.
- [x] 3. `internal/agentrun`: key file helpers, `agent-run` reads it.
- [x] 4. `internal/app`: `PreflightManaged`, key file in `StartAgent`, cleanup exemption, `prepareManaged` for docker; `CreateAgent` rules.
- [x] 5. CLI: `launch --runtime/--image/--agentctl-binary`, `agent start --agentctl-binary`, `config set runtime.agentctl_binary`, `agent show`, doctor; TUI detail.
- [x] 6. Tests (see Verification).
- [x] 7. `test/e2e.sh` section 11.
- [x] 8. Docs, examples, codemap.

## Out of scope

- Remote enrolment (#23). Building or publishing images. Mounting the operator's host login into the container. Per-agent Docker networks or egress filtering.

## Review and fixes

Found by my own smoke run and review before the first push:

1. **A dynamically linked agentctl crash-loops in alpine.** The design said to bind-mount `os.Executable()` on a matching Linux host. A plain `go build` with cgo gives a glibc-linked binary; in the smoke run the byok container (alpine, musl) restarted forever under `--restart unless-stopped` with no useful message while `agent list` said `running`. Fix: `BinarySelector` mounts the executable only when it has no `PT_INTERP` (`isStatic`); otherwise it falls through to the release download, or for a `dev` build fails naming `CGO_ENABLED=0` and `--agentctl-binary`. An explicit override is never second-guessed (node images have glibc). Release binaries are static (`CGO_ENABLED=0` in `.goreleaser.yaml`). Tests: `TestDynamicExecutableIsNotMounted`.
2. **The rw agent mount would have exposed the credentials for writing.** The credentials folder is inside the agent folder, so mounting the agent folder read-write let the agent rewrite its own cloud credentials, token file and key file (and the supervisor's view of `/run/agentctl` would diverge). Fix: the credentials folder is mounted again read-only over `/agentctl/agents/ID/credentials` (Docker applies nested mounts by depth). Verified in the smoke run (`touch /run/agentctl/z`: read-only file system; `docker inspect` shows rw=false for both).
3. **`WriteCredentials` cleanup would have deleted the key file.** Any `refresh` of a running agent drops files that no role wrote; `llm-key` would vanish mid-run. Fix: exempt `agentrun.KeyFile` (and refuse a module file of that name), tested with `RefreshRunning`.
4. **A mount path with a colon** breaks the `-v` syntax (it would mount something else or fail obscurely). `mountArg` refuses it, except a Windows drive letter.
5. **Failed start left a key file.** `StartAgent` cleanup now removes the token and the key file (`startCleanup`).
6. **TUI detail dropped the image** for managed agents (it only showed the runtime type); fixed.

Deviations from the brief:

- `docker stop -t 10` then `rm -f` applies to every docker agent, not only managed ones (one stop path; the old `rm -f` was a SIGKILL).
- `--security-opt no-new-privileges` is added for managed containers (not asked for; cheap and safe).
- The container architecture comes from `docker image inspect` (falling back to the daemon's), so an arm64 image on an amd64 host asks for the right binary.
- Which fake provider: the one inside the container (see Verification), not an HTTPS server with a test CA, because it needs no CA plumbing and leaves the base-URL rule alone.

## Verification

Tests added:

- `internal/runtime/agentbin_test.go`: binary selection (override wins, Linux same arch uses the executable, arch mismatch and non-Linux download through a fake `Fetcher`, `dev` builds fail naming `--agentctl-binary`, wrong-arch or non-ELF override, odd arch, dynamic executable skipped); `GitHubFetcher` against an `httptest` release (checksum verified, cached, second call offline, tampered archive, wrong-arch binary not cached, missing release, path in version).
- `internal/runtime/docker_args_test.go`: managed args (`--user`, `no-new-privileges`, the five mounts, working dir, command, env file), none of it for plain docker agents, colon refused, `docker stop -t 10` before `rm -f`.
- `internal/agentrun/agentrun_test.go`: `DockerKey`, `KeyEnv`, `ReadKeyFile`.
- `internal/app/managed_docker_test.go` (fake docker CLI): byok args and mounts, only expected mount sources, the key in neither args nor env, key file 0600 with the key, kept on refresh and removed on stop with the token; default workdir needs no mount; validation (no image, no key for each kind with the host-login wording, no listener, nothing left after a refused start, local agent with an image); wrong-arch and missing override errors.
- `test/e2e.sh` section 11 with `test/fakellm`.

Commands run: `gofmt -l .` (empty), `go vet ./...` with GOOS linux, windows and darwin, `go test -race ./...`, `make codemap-check`, `make lint`, `make e2e`.

**E2E design.** The fake provider (`test/fakellm`, an OpenAI-compatible `/chat/completions` that echoes the last user message) runs inside the container: the test image's entrypoint starts it on `127.0.0.1:18080` and then execs the supervisor, and the agent uses `--base-url http://127.0.0.1:18080`, which the "https except loopback" rule already allows. The only cross-network leg is the supervisor to `agentctl serve` over TLS, so the section skips cleanly (like section 10) when `nc` from the container to `host.docker.internal` fails. Chosen over an HTTPS fake with a test CA through `SSL_CERT_FILE` because it needs no certificate plumbing and tests the rule as it is. The section also checks that `docker inspect` and the container env hold no key, that the workspace and home folder are not mounted, a chat reply and a reply after `rotate-token`, and that stop removes the container and the key file.

**Smoke in this sandbox.** Containers here cannot reach host ports, so `AGENTCTL_E2E_HOSTNET=1` (new, documented in `docs/testing.md`) points `AGENTCTL_DOCKER` at a wrapper that adds `--network host` and `--add-host host.docker.internal:127.0.0.1`; with it section 11 ran in full and passed (chat reply and rotation through the TLS listener). A manual `launch --runtime docker` byok run with the same wrapper and a static build showed: container running, `docker inspect` has no key, mounts exactly the agent folder (rw), credentials (ro, twice), the binary (ro) and the custom workdir at `/work`, `-w /work`, `/run/agentctl` read-only, `llm-key` mode 0600, nothing of the host home visible, `agent list` showing `idle` and `doctor` reporting `managed docker`. Without the wrapper the section skips on the probe.

Not verified: the bridge-network route (CI exercises it), a non-root host uid (this sandbox runs as root, so `--user` is covered by the args unit test only), Docker Desktop on macOS or Windows (ownership mapping of the 0600 key file, the release download path against a real GitHub release), and the Claude Code and Codex images and CLIs (never built or run).

## Follow-ups

- If the key file's 0600 mode is unreadable on a Docker Desktop host, relax it to 0644 for non-Linux hosts (like the other credential files); not seen, but untested.
- Provider key rotation while a docker agent runs needs `agent stop` and `start` (the file is written at start only).
- A `--network` option and egress filtering for managed containers.
- #23 (remote enrolment) is the other half of Phase 3.
