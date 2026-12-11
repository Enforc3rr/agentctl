# CLI overview

The full, generated reference for every command and flag is in [reference/](reference/README.md). This page groups the commands by task.

## Global flags

| Flag | Effect |
|---|---|
| `--json` | machine-readable output for list and show commands |
| `-y`, `--yes` | answer yes to confirmations, for scripts |

Without a terminal, commands that would ask a question fail with a message naming the flag to pass instead, so scripts never hang. `agent delete` and `unbind` need `--delete-resources` or `--keep-resources` when there are cloud resources; `--yes` alone is not enough for those.

## Workspace and team

| Command | |
|---|---|
| `agentctl init [DIR]` | create a workspace (`--name`, `--member`) |
| `agentctl keygen` | create your key if missing and print the public half |
| `agentctl whoami` | your name, key and workspace |
| `agentctl team list` / `add NAME KEY` / `remove NAME` | who can decrypt the state |
| `agentctl config show` / `set KEY VALUE` / `unset KEY` | edit `agentctl.yaml` (`runtime.default`, `runtime.docker_image`, `name`, `modules.<module>.<key>`) |
| `agentctl secret set NAME` / `list` / `remove NAME` | secrets inside the encrypted state; `set` reads stdin or a hidden prompt |

## Agents

| Command | |
|---|---|
| `agentctl agents` | list agents (same as `agent list`) |
| `agentctl agent create NAME [-- COMMAND...]` | `--kind`, `--runtime`, `--image`, `--cmd`, `--workdir`, `--description`, `--label k=v`, `--env K=V` |
| `agentctl agent show NAME` | details, roles and effective permissions |
| `agentctl agent start NAME` / `stop NAME` | run or stop in the sandbox |
| `agentctl agent logs NAME` | output of the agent |
| `agentctl agent delete NAME` | asks what to do with cloud resources (`--delete-resources`, `--keep-resources`) |

## Roles and bindings

| Command | |
|---|---|
| `agentctl catalog MODULE [QUERY...]` | search grantable permissions (`--kind`, `--limit`, 0 for all) |
| `agentctl role create NAME -m MODULE` | from `--set key=value` (YAML values) or `--spec-file` (`-` for stdin) |
| `agentctl role list` / `show NAME` / `update NAME` / `delete NAME` | manage roles; delete only works when nothing is bound |
| `agentctl bind AGENT ROLE` | plan, confirm, apply (`--dry-run`, `--adopt ORPHAN`) |
| `agentctl unbind AGENT ROLE` | asks about resources (`--delete-resources`, `--keep-resources`) |
| `agentctl sync` | re-apply bindings after `role update` (`--role` to limit) |
| `agentctl perms AGENT` | effective permissions per module (`-m` to limit) |
| `agentctl orphan list` / `purge ID` | resources kept from deleted agents |

## Credentials

| Command | |
|---|---|
| `agentctl creds AGENT` | print credentials as shell exports (`--format env\|dotenv\|json`, `-m`, `--write`) |
| `agentctl run AGENT -- COMMAND...` | run one command with the agent's credentials |
| `agentctl refresh` | re-issue credential files for running agents (`--every 15m`) |

## Modules, audit, UI

| Command | |
|---|---|
| `agentctl module list` / `info MODULE` | built-in and plugin modules, their config and role spec keys |
| `agentctl audit` | audit log (`--agent`, `--limit`, 0 for all) |
| `agentctl tui` | the interactive UI (also `agentctl` with no arguments in a terminal) |
| `agentctl completion bash\|zsh\|fish\|powershell` | shell completion |
| `agentctl version` | the version |

## Environment variables

| Variable | Effect |
|---|---|
| `AGENTCTL_WORKSPACE` | use this workspace folder instead of searching upward from the current folder |
| `AGENTCTL_IDENTITY_FILE` | path of your identity file |
| `AGENTCTL_IDENTITY` | the identity itself (an `AGE-SECRET-KEY-...` string), for CI |
| `AGENTCTL_USER` | your name in a new workspace and the audit log fallback |
| `AGENTCTL_CACHE_DIR` | cache folder for catalogues |
| `AGENTCTL_DOCKER` | docker-compatible binary to use (e.g. `podman`) |

## Regenerating the reference

```sh
go run ./docs/gen docs/reference
```
