# 0045: Module command sets for managed agents

- **PR:** #45 (branch `commands`)
- **Status:** merged (2026-12-21)
- **Area:** `internal/module`, `internal/modules/gcp`, `internal/agentrun`, `internal/app`, `internal/cli`, `internal/tui`, docs

## Goal

A managed agent at `read` or `edit` access has no shell, so it cannot run `gcloud`; `full` allows everything. A module can now offer named sets of commands, the operator ticks the ones an agent may run, and anything else is refused. GCP is the first module.

## Design

- **agentctl runs the commands, not a shell.** The agent gets one tool, `run_command`, that takes an argument list. For claude-code and codex it is a small MCP server in the agentctl binary; for byok it is the same function. Text patterns such as claude's `Bash(gcloud *)` were rejected: they filter what is sent to a real shell.
- **Each module describes its own sets**: program, exact subcommand, allowed flags and values. Unknown flags are refused. The host never switches on a module name.
- **Commands use the agent's own cloud access.** The module supplies the environment from the agent's bound role and never falls back to the operator's login.
- **The ticked sets are in the encrypted state.** The host resolves them at start and the agent cannot change them at `read` or `edit` access.
- **Every call is in the transcript**, refused ones included.

## Design details (as built)

- **Contract** (`internal/module/commands.go`): optional `Commander` (`CommandSets`, `CommandEnv`), plugin capability `commands` (methods `commands`, `command_env`). `module.Commands` and `module.CommandEnvFor` validate every answer, built-in or plugin: bare program names with a deny list of shells, interpreters and launchers, exact lowercase subcommand words, long flags by exact name, value rules (fixed, enum, anchored RE2 pattern, `var` from the host, free), counts for positionals, limits on sizes, reserved environment names and placeholders.
- **Rules and runner** (`internal/agentcmd`): `Rules.Check` matches an argv (no control characters, no `--`, no short or abbreviated flags, one use of each flag, values never start with a dash, value passed on as `--flag=value`), `Runner` runs it, `Server` is the MCP server. `agent start` resolves the ticked sets into `commands.json` (`agentrun.WriteRules`), validated again when read; the supervisor refuses to start if it cannot read it.
- **Credentials**: the GCP module reads the role's token from `gcp-gcloud-token-<role>` (new file, no trailing newline) through `CLOUDSDK_AUTH_ACCESS_TOKEN_FILE`. Local and Docker agents already get that file written, and refreshed in place by `agentctl refresh`, in the credentials folder; the runner reads it on every call. Missing or empty file: the call is refused, with no fallback.
- **State**: `ManagedSpec.Commands` (`module:set`), state format 5 only while some agent has sets (`FormatVersion` now takes the highest needed).

## Deviations and choices where the brief left room

- **One role per module.** The brief says "the agent's own bound role". With two roles of the same module bound, which login a command runs as would be a guess, so the start is refused and says why (also for no role and an expired role).
- **`full` access gets no tool.** An agent at `full` has a shell (and byok's own shell tool is already called `run_command`), so ticked sets are kept but not used, and the CLI and `agent commands` say so.
- **`--project` is a `var` rule**, not a fixed value: the project is only known per role, so the module supplies it in `CommandEnv.Vars`. Passing the role's project is allowed, any other is refused.
- **The hint** for permission errors is part of `CommandEnv` (so any module can give one).
- **Docker** checks the program with `docker run --rm --network none --entrypoint sh IMAGE -c 'command -v'`, so the image needs `sh` for the check; a missing `sh` fails the start with a message that says so.
- **Windows**: only `.exe` and `.com` programs run. GCP therefore does not work on Windows (gcloud is a `.cmd`); the error says to use Linux, macOS or Docker.
- **Older problem 1**: `WriteCredentials` and the local runtime's `agent.log` open, write, chmod and prune through `safefs` (new `OpenAppend`, `Chmod`, `RemoveAll`); `agent logs` reads with a size cap. `issueControlToken` and `RotateToken` still write their token files by path, as before (not in the brief; the control lock covers them, and the credentials folder is read-only in Docker).
- **Older problem 2**: `StopAgent` removes the credentials folder and revokes the token in one step under the control lock (`wipeCredentials`). `TestRotateVsRotate` style tests are unchanged; `TestStopWaitsForControlLock` is the deterministic form of `TestRotateVsStop`.

## Items

- [x] 1. Contract, validation and plugin capability
- [x] 2. Rule checking and running without a shell
- [x] 3. The tool for claude-code, codex and byok
- [x] 4. GCP command sets and environment
- [x] 5. State, CLI and agent page
- [x] 6. Older problems: credentials folder and agent.log through safefs, token lock on stop
- [x] 7. Docs and tests

## Out of scope

The question in the AI panel (#47), other modules' command sets, alerts (#46).

## Review and fixes

Self-review: the first GCP `--zones` pattern was rejected by RE2 (nested repeat count); contract validation caught it and the pattern was simplified.

Security review (PR comment, no blockers) and what was done:

1. **commands.json integrity.** `agent start` writes the file, computes its SHA-256 and puts the hash in the supervisor's environment (`AGENTCTL_RULES_SHA256`; for Docker also in the container's environment). The supervisor reads the file once with `agentrun.ReadRules(dir, hash)`, which refuses on any mismatch (edited, planted with no hash, deleted, linked, not valid rules), keeps the rules in memory and never reads the file again. The hash then goes to the MCP tool server as a command-line argument (`agent-tools --rules-sha256 H`, in the `--mcp-config` JSON for claude, in `-c mcp_servers.agentctl.args` for codex), and `agent-tools` reads the file once and checks it against that hash too (the file can change between the supervisor's check and claude starting the server). The byok tool uses the supervisor's in-memory rules. **Why the agent cannot change the hash:** it lives in the supervisor's environment and in the arguments of processes the supervisor starts; the agent is a child of those processes (or, in Docker, a process in the container that cannot write another process's environment or arguments; the process arguments are fixed when the process starts, and the supervisor drops the variable from its own environment after reading it, so the agent's tools never inherit it: `ChildEnv` removes every `AGENTCTL_` variable anyway). The hash is not secret, so it being readable in `/proc` does no harm: reading it does not let the agent write a file that matches. In Docker the file is also mounted read-only over the read-write agent folder (`ManagedMounts.Rules`). Tests: a tampered, planted, deleted and linked file on `ReadRules`, on `agent-tools` and on `agent-run` (byok and claude), and the read-only mount order.
2. **Authentication failures.** A 401, `UNAUTHENTICATED`, `invalid_grant`, an expired or invalid token or credential: the error shown to the model names the agent and says to run `agentctl refresh`, and that credentials are not renewed automatically yet. Renewal is #46 and is not built here; the docs say so.
3. **MCP server.** The server reads input in one goroutine and runs one command in the background, so `ping`, `tools/list` and `notifications/cancelled` are answered while it runs. A cancel for the running request kills the command's process group and sends no answer. When stdin closes or the server gets SIGINT or SIGTERM, the running command is killed before the server exits. A second `tools/call` while one runs is refused at once with a result that says one command runs at a time (no queue: the model waits for the answer). On Linux the command also gets `Pdeathsig = SIGKILL` (the runner pins its goroutine to one OS thread until the command ends, because the kernel ties the signal to the thread), so a SIGKILLed server takes its command with it. Elsewhere (macOS, Windows) that is a documented limit: a SIGKILLed server leaves its one running command to finish on its own (it has no stdin and writes to a closed pipe).
4. **Nits.** `CLOUDSDK_CORE_CHECK_GCE_METADATA=false` is always set for GCP (test over several roles and projects). Argv values are redacted one by one before they are quoted into the transcript line. Credential errors shown to the model carry no host path (nor do program errors). `StopAgent` removes the credentials folder through safefs (`wipeCredentials`; a link in its place is removed, not followed; test). The deny list now has ionice, flock, taskset, chrt, numactl, runuser, setpriv, npx, pnpx, bunx, uvx, uv, pipx, pip, npm, pnpm, yarn, poetry, nix, cargo, systemd-run, bwrap, firejail and similar launchers; the docs say a plugin is trusted code anyway (it runs with your rights and can name any program the deny list does not know).
5. **docs/codemap.md shrank from 1,469 to 408 lines** because the generator (`tools/codemap`, `maxLines = 1500`) switches to a terser layout when the full one passes 1,500 lines, and this PR's new packages pushed it over; not a mistake, nothing to undo.

## Verification

- gofmt clean; `make lint`; `go vet ./...` for linux, windows and darwin; `go run ./tools/codemap -check`; `go run ./docs/gen docs/reference`.
- `go test -race ./...` passed (exit 0), and again after the review fixes. CI on the pushed branch: codemap, e2e, install-script, plan, test (ubuntu) and test (windows) all passed.
- Tests use fake `gcloud` scripts, a fake `docker` and fake modules; no real cloud, LLM API, gcloud, claude or codex was run.
- Not run: `make e2e` and `make demo` locally; anything needing a real claude, codex, gcloud or Docker (see Follow-ups).

## Follow-ups

- Verify against a real claude (2.1.x): that `--restricted` and `--tools=Read,Grep,Glob` leave `mcp__agentctl__run_command` available, and that `dontAsk` plus `--allowedTools` lets it run. Only the command line shape was checked against `claude --help`.
- Verify the codex `-c mcp_servers.agentctl.*` keys and that codex lists the tool in read-only sandbox mode.
- Verify against a real gcloud that the token file is read without trimming and that every allowed flag exists.
- `issueControlToken` and the token rotation write by path in the credentials folder; move them to safefs as well.
