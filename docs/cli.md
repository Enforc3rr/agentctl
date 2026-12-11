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
| `agentctl sync` | re-apply bindings after `role update` (`--role`, `--agent` to limit) |
| `agentctl sync --check` | report drift without changing anything; exit 2 on drift (see [Drift detection](#drift-detection)) |
| `agentctl perms AGENT` | effective permissions per module (`-m` to limit) |
| `agentctl orphan list` / `purge ID` | resources kept from deleted agents |

### Drift detection

`agentctl sync --check` plans every binding the way `sync` does but never applies, asks or writes state. Someone editing an IAM role by hand, or a `role update` nobody synced, shows up as drift. It prints one block per binding (`--role NAME` and `--agent NAME` limit it):

```
indexer / bq-writer: in sync
reviewer / repo-ci: drift
  ~ update  installation token permissions  (contents: read -> write)
old-bot / s3-read: expired (run `agentctl expire`)
```

| Status (`--json`) | Meaning | Counts as |
|---|---|---|
| `in_sync` | the plan has no changes | ok |
| `drift` | the plan has changes | drift |
| `incomplete` | an earlier apply failed partway: `agentctl bind AGENT ROLE` again | drift |
| `expired` | the binding passed its expiry and still holds cloud access until `agentctl expire` runs; it is not planned | drift |
| `error` | the plan failed (cloud unreachable, credentials, ...); other bindings are still checked | error |

Exit codes: `0` everything in sync, `2` drift, an incomplete or an expired binding, `1` at least one binding could not be checked (errors win over drift). With `--json` the output is an array of `{agent, role, module, status, changes, error}`. An `--agent` or `--role` that doesn't exist is an error, so a typo can't make the check pass.

The check never writes to the state, and the built-in modules only read from the cloud in a plan. A plugin's plan is as read-only as the plugin makes it: agentctl sends it `dry_run: true` and trusts it to honour that, which is one more reason to read a plugin before `agentctl module trust`.

Run it from CI or cron. A GitHub Actions job that fails when the cloud has drifted:

```yaml
- name: Check for drift
  run: agentctl sync --check
  env:
    AGENTCTL_IDENTITY: ${{ secrets.AGENTCTL_IDENTITY }}
```

or a nightly cron line that mails the report on drift:

```
0 6 * * *  cd /srv/agents && agentctl sync --check || mail -s "agentctl drift" ops@example.com
```

Fix drift with `agentctl sync`.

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
| `agentctl doctor` | check identity, workspace, modules and runtimes (see [Doctor](#doctor)) |
| `agentctl audit` | audit log (`--agent`, `--limit`, 0 for all) |
| `agentctl tui` | the interactive UI (also `agentctl` with no arguments in a terminal) |
| `agentctl completion bash\|zsh\|fish\|powershell` | shell completion |
| `agentctl version` | the version |

## Doctor

`agentctl doctor` prints one line per check, `ok`, `warn` or `fail`, with a `fix:` hint under each warning and failure:

```
ok    identity           /home/me/.config/agentctl/identity.txt (key age1...)
ok    workspace          acme (/srv/agents): 3 agent(s), 4 role(s), 6 binding(s)
warn  gitignore          .agentctl/ is not in .gitignore (it holds per-machine data and credentials)
                         fix: echo '.agentctl/' >> /srv/agents/.gitignore
ok    module gcp         project proj-1
fail  module github      github API 401: A JSON web token could not be decoded
                         fix: check modules.github in agentctl.yaml and your credentials
warn  module slack       untrusted plugin, not run
                         fix: agentctl module trust slack
skip  modules            not configured: aws, kubernetes
info  runtime docker     no agent uses the docker runtime
info  version            agentctl v0.4.0, state format 2
```

| Check | What it looks at |
|---|---|
| identity | the identity file (`AGENTCTL_IDENTITY_FILE`) or `AGENTCTL_IDENTITY` loads; on Unix the file is not readable by group or others (`chmod 600`) |
| workspace | the workspace is found, the state decrypts with your key, validates, and your key is in the recipient list; shows the counts; warns when `.agentctl/` is not git-ignored in a git repo, and about expired bindings (`agentctl expire`), incomplete bindings (bind again) and orphans (`agentctl orphan list`) |
| module NAME | one cheap authenticated read per built-in module that has a `modules.NAME` entry in `agentctl.yaml` or is used by a role, plus every discovered plugin; 10 seconds each, all at once. AWS: STS GetCallerIdentity (prints account and ARN); GCP: read the project's IAM policy; GitHub: `GET /app` with the App key (PAT roles are checked when bound); Kubernetes: `GET /version` for the server version, then a SelfSubjectAccessReview, which proves the credentials work (`/version` alone answers without them) and warns if they can't create service accounts. Plugins are only checked for answering `info`. Untrusted workspace plugins are reported and never run |
| runtime | with Docker agents: the `docker` CLI exists and the daemon answers; for local agents: the command binary is on `PATH` (warn) |
| version | agentctl version and state format |

Exit code `0` unless a check failed (warnings are fine), `1` otherwise. `--json` prints `[{check, status, message, hint}]`; `status` is `ok`, `warn`, `fail`, `info` or `skip`. Secrets are never printed.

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
