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
| `agentctl role create NAME -m MODULE` | from `--set key=value` (YAML values) or `--spec-file` (`-` for stdin); permission names are checked against the catalogue (`--no-check` to skip) |
| `agentctl role list` / `show NAME` / `update NAME` / `delete NAME` | manage roles; delete only works when nothing is bound; update checks names like create (`--no-check`) |
| `agentctl bind AGENT ROLE` | plan, confirm, apply (`--dry-run`, `--adopt ORPHAN`, `--for 4h`, `--until TIME`) |
| `agentctl expire` | remove expired bindings and delete their resources (`--dry-run`) |
| `agentctl unbind AGENT ROLE` | asks about resources (`--delete-resources`, `--keep-resources`) |
| `agentctl sync` | re-apply bindings after `role update` (`--role` to limit) |
| `agentctl perms AGENT` | effective permissions per module (`-m` to limit) |
| `agentctl orphan list` / `purge ID` | resources kept from deleted agents |

### Checking permission names

`role create` and `role update` look every permission in the spec up in the module's catalogue (AWS actions and AWS-managed policy ARNs, GCP predefined roles, GitHub App permissions, a Kubernetes `cluster_role`). A name that is not there is rejected with the closest matches:

```
unknown permission "s3:GetObjekt" (did you mean s3:GetObject?)
use --no-check to save anyway
```

AWS wildcards such as `s3:Get*` pass if they match at least one real action, and AWS names are compared without regard to case. If the catalogue cannot be loaded (offline, no kubeconfig), you get a warning and the role is saved. Plugin modules are not checked.

### Time-boxed bindings

```sh
agentctl bind reviewer s3-reader --for 4h        # also 30m, 2d, 1d12h
agentctl bind reviewer s3-reader --until 2026-12-31T18:00:00Z
agentctl expire --dry-run                         # list what has expired
agentctl expire -y                                # remove it (run this from cron or CI)
```

`--for` and `--until` are mutually exclusive, must be in the future and at most 90 days away. Binding again with one of them renews the expiry, and `--permanent` removes it; binding again without them leaves it as it is. An expired binding is not renewed by a plain `bind`: pass `--for`, `--until` or `--permanent`, or remove it with `agentctl expire`. `sync` skips expired bindings. `role update` checks only permissions the update adds, so a role saved earlier with `--no-check` can still be edited. `agentctl perms` and `agent show` print `expires in 3h12m` or `EXPIRED` next to the role. See [concepts](concepts.md#expiring-bindings) for what is enforced and when.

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
