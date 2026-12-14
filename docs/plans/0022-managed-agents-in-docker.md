# 0022: Managed agents in Docker

- **PR:** #22 (branch `docker-managed`)
- **Status:** merged (2026-12-14)
- **Area:** `internal/runtime` (docker args, agent binary selection and download), `internal/app` (start, preflight, key file), `internal/agentrun` (key file), `internal/model/managed.go`, `internal/cli` (`launch`, `agent start`, `doctor`, `config set`), `internal/tui/detail.go`, `test/e2e.sh`, `docs/managed-agents.md`, `docs/runtimes.md`, `examples/docker`

## Goal

Phase 3 part 2. Managed agents (Claude Code, Codex, BYOK) have always run as the operator's OS user, so "full" access meant the operator's whole account (plans 0014 and 0015 call this the "same OS user" gap). This lets them run in a Docker container, with `agentctl agent-run` supervising inside it and only a few mounts visible. It uses the TLS listener from 0021 to clock in and chat.

## Design

1. **Allowed, but only with the listener.** `model.ValidateManaged` accepts runtime `docker`. `App.PreflightManaged` (used by `launch` before anything is created, and by `StartAgent`) fails early when `control.listen` is not set in `.agentctl/control.json`, with the `config set control.listen` hint, because a containerised supervisor cannot be chatted with otherwise.
2. **The supervisor runs in the container.** The command is `/opt/agentctl/agentctl agent-run ID` (`runtime.ContainerBinary`). The binary comes from `runtime.BinarySelector.Select(arch)`, in this order: the override (`--agentctl-binary PATH` on `launch` and `agent start`, or config `runtime.agentctl_binary`; must be a Linux ELF of the container's architecture); the running executable when the host is Linux and its arch matches (bind-mounted read-only, symlinks resolved); a cached release download of the running version (`GitHubFetcher`, behind the `Fetcher` interface: fetches `agentctl_VER_linux_ARCH.tar.gz` and `checksums.txt` from the GitHub release, verifies the SHA-256 like `install.sh`, caches under `$AGENTCTL_CACHE_DIR` or the user cache dir); otherwise an error. A `dev` build that is not Linux-matching fails naming `--agentctl-binary` and `runtime.agentctl_binary`. The container architecture is `docker image inspect --format {{.Architecture}}`, falling back to the daemon's.
3. **Mounts, and nothing else.** `AGENT_DIR` (the per-agent folder, with `managed.json`, session and history files, the default `work` folder and a `home` folder) read-write at `/agentctl/agents/ID`; the credentials folder read-only at `/run/agentctl` and again read-only over `/agentctl/agents/ID/credentials`, so the read-write agent mount does not let the agent rewrite its own credentials; the agent binary read-only; a custom workdir read-write at `/work` (the default workdir is inside the agent folder and needs no mount). The container's working directory is the workdir. Never the workspace, `.agentctl`, the identity or `$HOME` (`checkManagedWorkdir` already refuses a workdir that contains or sits inside `.agentctl`). `HOME` is `/agentctl/agents/ID/home`, so CLIs have a writable home. On Linux the container runs as the host `uid:gid` (`--user`), so files in the workdir stay owned by the operator; the existing docker runtime sets no user and makes credential files 0644 for that reason, and the key file stays 0600 because the uid matches. On macOS and Windows no `--user` is given (Docker Desktop maps ownership). `--security-opt no-new-privileges` is added for managed containers. Host paths with a colon are refused (the `-v` syntax cannot carry them).
4. **Provider key as a file.** The key never goes in the container env (`docker inspect` shows env). `StartAgent` writes it to `credentials/llm-key` (`agentrun.KeyFile`, mode 0600) and passes `AGENTCTL_LLM_KEY_FILE=/run/agentctl/llm-key`. `agent-run` reads the file; byok uses it as `APIKey`, claude-code and codex get `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` and `CODEX_API_KEY` in the child's environment (as in local mode). The credentials cleanup keeps the file, `StopAgent` removes the whole folder, and a failed start removes it. (Superseded by review item 8: the key is now a read-once file in its own folder.) claude-code and codex in Docker need a stored key (anthropic or openai): the operator's host login (`~/.claude`, `~/.codex`) is not mounted, and the error says so.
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

Security review of the pushed PR (second round of commits):

Blockers:

7. **Workdir symlink escape.** `checkManagedWorkdir` compared paths as strings. `--workdir ~/link` where `link -> .agentctl` (or to another agent's folder, or a parent of it) passed, and the container then got the workspace's tokens, every agent's credentials and the key. A default `work` folder that the agent (which has the agent folder read-write) replaced by a link would have been followed on the next start. Fix: `checkManagedWorkdir` (now `internal/app/workdir.go`) resolves the folder and every parent (`evalExisting`, also for folders that do not exist yet), refuses anything that resolves into, onto or around `.agentctl`, contains the identity file, or is the home folder or contains it, and returns the resolved path, which is what is mounted and used as the working directory. The default folder must still resolve inside the agent's own folder. Tests: `TestManagedWorkdirSymlinks` (link to `.agentctl`, to another agent, a linked parent, home, the identity folder, a missing path under a link, a default folder linked out), `TestManagedDockerMountsResolvedWorkdir`.
8. **The key was readable by the agent's own tools (byok full).** It sat in the credentials mount for the container's life, so `cat /run/agentctl/llm-key` in `run_command` printed it. Fix, best effort: the key is written per start to a private 0700 folder outside the agent folder (`.agentctl/secrets/ID`, only `llm-key`), mounted read-write at `/run/agentctl-secret`; the supervisor reads it at startup and deletes it at once (`ReadKeyFile`), and on Linux calls `prctl(PR_SET_DUMPABLE, 0)` (plain `syscall`, no new dependency; `golang.org/x/sys` is only an indirect module here) so same-uid tools cannot read its memory. Because the key is readable once, managed containers have `--restart no`, and a supervisor that finds no key exits saying to run `agentctl agent start`. Stop, a failed start and the next start remove the folder. claude-code and codex still get the key in the CLI's own environment (they need it there): documented, not fixable. Tests: `TestDockerKey` (file deleted after read, second read explains the restart), `TestHardenProcessClearsDumpable` (PR_GET_DUMPABLE is 0), `TestManagedDockerByokArgsAndKey` (secret folder holds one file, mounted, not in credentials), e2e (file gone from the mount, restart policy `no`).

Should fix:

9. **Cache.** The download cache now lives only in the user cache folder (`AGENTCTL_CACHE_DIR` or the OS one; the old fallback to `os.TempDir()` is gone and an empty cache folder fails). Failure scenario: another local user pre-creates `/tmp/agentctl-linux/1.2.3/amd64/agentctl` and the operator mounts it. Folders are 0700 and must be owned by the user and not group or world writable (`trustedPath`); the verified SHA-256 is stored next to the binary and compared before every use, so a swapped cached file is fetched again (or refused offline). Tests: `TestCacheIsReverifiedAndTrusted`.
10. **Download.** Redirects are limited to `github.com`, `objects.githubusercontent.com` and `release-assets.githubusercontent.com` (plus the base host in tests), never https to http, at most 5. `checksums.txt` comes from the same release, so it is documented as not a signature. Test: `TestRedirectsAreRestricted`.
11. **Container hardening.** `--cap-drop ALL`, `--pids-limit 512`, `--restart no`, `--read-only --tmpfs /tmp` (default on for byok, off for claude-code and codex, `runtime.read_only_root` to change). A root operator no longer gets a root container: the owner of the working folder, or 65532, runs it, and agentctl `chown`s the agent folder tree (not credentials, not following links) and, when it is root-owned, the top of a custom working folder (with a notice). Docs note that `host-gateway` exposes host services bound to 0.0.0.0. Verified in the smoke run (uid 65532, caps dropped, files in the workdir owned by 65532).
12. **`Docker.Stop`** stopped at a failed `docker stop` and left the container, credentials and key behind. Now it always tries `rm -f` and joins both errors; `StopAgent` removes credentials, the secret folder and the token even when the sandbox stop fails (the agent stays marked running, the error is returned). Tests: `TestDockerStopFailureStillRemoves`, `TestStopCleansUpWhenDockerStopFails`.
13. **Stale secret folders** are removed at `agent start`, `agent stop` and a failed start, and `doctor` warns about leftovers (`managed secrets`). Test: `TestStaleSecretRemovedOnStartAndReported`. A reboot or crash can leave one until then (documented).
14. **`isStatic`** treated an unparseable file as static; now it is not static. Test: `TestNotELFIsNotStatic`.
15. **Agent-written files.** The container writes only inside the agent folder. The host never execs or takes a path from anything there: `managed.json` is written by the host and only re-read by the supervisor in the container; the host reads no session or history file. `chownTree` uses `Lchown` and `WalkDir` (no link following) and `RemoveAll` does not follow links. Test: `TestAgentDirSymlinksAreNotFollowedOnStopAndDelete` (planted links in the agent folder and in `work` survive stop and delete without touching their targets).

16. **Never chown a user-supplied `--workdir`.** Item 11 above chowned a root-owned custom working folder to the container user. Failure scenario: a mistaken `--workdir /etc`, or a shared repo, changes owner on a root `agent start`. Now only the agent folder (including the default `work` folder agentctl created) is handed to the container user. A custom folder whose owner differs from the container uid is refused: "run agentctl as a non-root user, or chown DIR to UID yourself, or set --container-user to a non-root uid that owns it". `--container-user UID[:GID]` (on `launch` and `agent start`, or `runtime.container_user`) sets the uid; root is refused. Test: `TestCustomWorkdirOwnerNeverChanges` (owner stays root after refusals, and stays 4242 when it already matched).

Nits: image names with a leading `-` or whitespace are refused (`checkImageName`, and `--` before the image in `docker run`); `CreateAgent` checks the listener for docker managed agents; the e2e mount check now fails on any host path other than the agent folder, its credentials, its secret folder and the binary.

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

- Sign releases (cosign or minisign) and verify the signature in `GitHubFetcher`; `checksums.txt` alone is only an integrity check.

- If the key file's 0600 mode is unreadable on a Docker Desktop host, relax it to 0644 for non-Linux hosts (like the other credential files); not seen, but untested.
- Provider key rotation while a docker agent runs needs `agent stop` and `start` (the file is written at start only).
- A `--network` option and egress filtering for managed containers.
- #23 (remote enrolment) is the other half of Phase 3.
