# 0045: Module command sets for managed agents

- **PR:** #45 (branch `commands`)
- **Status:** ready for review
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

Self-review of the refusal matrix found one real problem: the first GCP `--zones` pattern was rejected by RE2 (nested repeat count), so contract validation caught it and the pattern was simplified. No other fixes were needed after the tests.

## Verification

- gofmt clean; `make lint`; `go vet ./...` for linux, windows and darwin; `go run ./tools/codemap -check`; `go run ./docs/gen docs/reference`.
- `go test -race ./...` passed twice (exit 0). CI on the pushed branch: codemap, e2e, install-script, plan, test (ubuntu) and test (windows) all passed.
- Tests use fake `gcloud` scripts, a fake `docker` and fake modules; no real cloud, LLM API, gcloud, claude or codex was run.
- Not run: `make e2e` and `make demo` locally; anything needing a real claude, codex, gcloud or Docker (see Follow-ups).

## Follow-ups

- Verify against a real claude (2.1.x): that `--restricted` and `--tools=Read,Grep,Glob` leave `mcp__agentctl__run_command` available, and that `dontAsk` plus `--allowedTools` lets it run. Only the command line shape was checked against `claude --help`.
- Verify the codex `-c mcp_servers.agentctl.*` keys and that codex lists the tool in read-only sandbox mode.
- Verify against a real gcloud that the token file is read without trimming and that every allowed flag exists.
- `issueControlToken` and the token rotation write by path in the credentials folder; move them to safefs as well.
