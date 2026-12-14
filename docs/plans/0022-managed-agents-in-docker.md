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
- [ ] 1. `internal/runtime`: `ManagedMounts` in `Spec`, args builder, `Stop` with timeout, `ImageArch`.
- [ ] 2. `internal/runtime/agentbin.go`: `BinarySelector`, ELF check, `Fetcher`, `GitHubFetcher`, tests.
- [ ] 3. `internal/agentrun`: key file helpers, `agent-run` reads it.
- [ ] 4. `internal/app`: `PreflightManaged`, key file in `StartAgent`, cleanup exemption, `prepareManaged` for docker; `CreateAgent` rules.
- [ ] 5. CLI: `launch --runtime/--image/--agentctl-binary`, `agent start --agentctl-binary`, `config set runtime.agentctl_binary`, `agent show`, doctor; TUI detail.
- [ ] 6. Tests (see Verification).
- [ ] 7. `test/e2e.sh` section 11.
- [ ] 8. Docs, examples, codemap.

## Out of scope

- Remote enrolment (#23). Building or publishing images. Mounting the operator's host login into the container. Per-agent Docker networks or egress filtering.

## Review and fixes

(Filled in as findings come up, each with its failure scenario.)

## Verification

(To be filled in.)

## Follow-ups

(To be filled in.)
