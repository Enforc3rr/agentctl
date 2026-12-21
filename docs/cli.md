# CLI overview

The full, generated reference for every command and flag is in [reference/](reference/README.md). This page groups the commands by task.

## Global flags

| Flag | Effect |
|---|---|
| `--json` | machine-readable output for list and show commands |
| `-y`, `--yes` | answer yes to confirmations, for scripts |
| `--connection MODULE=NAME` | use connection NAME of MODULE for this command instead of the default on this machine (repeatable; see [Connections](concepts.md#connections)) |

Without a terminal, commands that would ask a question fail with a message naming the flag to pass instead, so scripts never hang. `agent delete` and `unbind` need `--delete-resources` or `--keep-resources` when there are cloud resources; `--yes` alone is not enough for those.

## Workspace and team

| Command | |
|---|---|
| `agentctl init [DIR]` | create a workspace (`--name`, `--member`) |
| `agentctl keygen` | create your key if missing and print the public half |
| `agentctl whoami` | your name, key and workspace |
| `agentctl team list` / `add NAME KEY` / `remove NAME` | who can decrypt the state |
| `agentctl config show` / `set KEY VALUE` / `unset KEY` | edit `agentctl.yaml` (`runtime.default`, `runtime.docker_image`, `clock_in.interval`, `clock_in.token_grace`, `tui.serve`, `name`, `modules.<module>.<key>`) |
| `agentctl secret set NAME` / `list` / `remove NAME` | secrets inside the encrypted state; `set` reads stdin or a hidden prompt |

`team add/remove` and `config set/unset` re-read `agentctl.yaml` under the workspace lock, so two people editing at once do not lose each other's change. If saving the state fails, `agentctl.yaml` is put back as it was and no success message is printed.

## Agents

| Command | |
|---|---|
| `agentctl agents` | list agents (same as `agent list`); the ACTIVITY column shows the last heartbeat, see [clock-in](clock-in.md) |
| `agentctl agent create NAME [-- COMMAND...]` | `--kind`, `--runtime`, `--image`, `--cmd`, `--workdir`, `--description`, `--label k=v`, `--env K=V` |
| `agentctl agent show NAME` | details, activity (state, task, last seen), roles and effective permissions |
| `agentctl agent start NAME` / `stop NAME` | run or stop in the sandbox |
| `agentctl agent logs NAME` | output of the agent |
| `agentctl agent schedule NAME` | show a managed agent's schedule; `--every`, `--at`, `--days`, `--session`, `--pause`, `--resume`, `--off` change it, see [schedules](managed-agents.md#schedules) |
| `agentctl agent commands NAME` | show the module command sets a managed agent may run; `--allow MODULE:SET` and `--remove MODULE:SET` change them (next start), see [command sets](managed-agents.md#module-command-sets) |
| `agentctl module commands MODULE` | list a module's command sets with the exact commands; `--allow MODULE:SET` on `launch` and `agent create` ticks them |
| `agentctl agent runs NAME` / `run-now NAME` / `transcript NAME [RUN\|last]` | recorded runs (`--json`, `--delete RUN\|all`), one scheduled run now, one transcript, see [transcripts](managed-agents.md#transcripts) |
| `agentctl agent delete NAME` | asks what to do with cloud resources (`--delete-resources`, `--keep-resources`) |

## Roles and bindings

| Command | |
|---|---|
| `agentctl catalog MODULE [QUERY...]` | search grantable permissions (`--kind`, `--limit`, 0 for all) |
| `agentctl role create NAME -m MODULE` | from `--set key=value` (YAML values) or `--spec-file` (`-` for stdin); permission names are checked against the catalogue (`--no-check` to skip) |
| `agentctl role list` / `show NAME` / `update NAME` / `delete NAME` | manage roles; delete only works when nothing is bound; update checks names like create (`--no-check`); `--set a.b=c` changes one entry of a nested map and keeps the rest, and `--unset KEY` (dotted paths work) removes a key; the audit log records which keys changed |
| `agentctl role add ROLE PERMISSION...` / `remove ROLE PERMISSION...` | add or remove single permissions without rewriting the spec (see [Editing a role's permissions](#editing-a-roles-permissions)); `add` checks new names like create (`--no-check`) |
| `agentctl bind AGENT ROLE` | plan, confirm, apply (`--dry-run`, `--adopt ORPHAN`, `--for 4h`, `--until TIME`) |
| `agentctl expire` | remove expired bindings and delete their resources (`--dry-run`); it removes exactly the bindings it listed (by binding id, also in `--json`), so one renewed or re-created in between is left alone |
| `agentctl unbind AGENT ROLE` | asks about resources (`--delete-resources`, `--keep-resources`); also cleans the agent's local credentials folder, see below |
| `agentctl sync` | re-apply bindings after `role update` (`--role`, `--agent` to limit) |
| `agentctl sync --check` | report drift without changing anything; exit 2 on drift (see [Drift detection](#drift-detection)) |
| `agentctl perms AGENT` | effective permissions per module (`-m` to limit) |
| `agentctl who PERMISSION` | reverse of `perms`: the roles that grant a permission and the agents bound to them (`-m` to limit). Reads saved roles; doesn't call cloud APIs (plugin modules run their executable to list a role's permissions). Case-insensitive; `*` on either side matches any run of characters (a role granting `s3:*` matches `s3:GetObject`; `s3:Get*` matches a role granting `s3:GetObject`); no substring match. Roles that can't be checked (untrusted or failing plugin, module without support) are listed as skipped, also when nothing else matches. Exit 0 when nothing matches |
| `agentctl unused AGENT` | permissions the agent has not used recently, AWS and plugins that declare `usage` (`--since 90d`; see [Unused permissions](#unused-permissions)) |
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

AWS wildcards such as `s3:Get*` pass if they match at least one real action, and AWS names are compared without regard to case. If the catalogue cannot be loaded (offline, no kubeconfig), you get a warning and the role is saved. Plugins are checked too if they declare the `permissions` capability.

### Editing a role's permissions

`role update --set` replaces a whole key, so adding one action means retyping the list. `role add` and `role remove` change single permissions instead:

```sh
agentctl role add s3-reader s3:GetObject s3:ListBucket
agentctl role remove s3-reader s3:ListBucket
agentctl role add repo-ci contents:write      # replaces contents:read
```

Each id goes to the spec key the module reads it from:

| Module | Id | Spec key |
|---|---|---|
| aws | `service:Action` (wildcards allowed) | `actions` |
| aws | managed policy ARN | `managed_policies` |
| gcp | `roles/...` | `roles` |
| github | `name:level` (`remove` also takes `name`) | `permissions`; a new level replaces the old one |
| kubernetes | ClusterRole name | `cluster_role`. A role binds exactly one, so `add` replaces it and `remove` of the only one is refused (delete the role instead). Roles with inline `rules` are edited with `role update` |

Adding something that is already there changes nothing, new ids are appended at the end, and removing something the role does not have is an error naming it. The result is validated like any spec, the change is logged as `role.update` with detail like `+s3:GetObject,-s3:ListBucket`, and, as with `role update`, bound agents get it on the next `agentctl sync`. `--json` prints the new spec. Plugins support these commands if they declare the `edit` capability; otherwise use `role update`.

### Unused permissions

```sh
agentctl unused reviewer
agentctl unused reviewer --since 30d --json
```

For each role bound to the agent, lists the permissions that were not used within `--since` (default `90d`; `d`, `h`, `m` suffixes work like `bind --for`): never used first, then last used before the cut-off. Used permissions follow on one dimmed line. When the role's spec names the unused permissions explicitly, the last line suggests `agentctl role remove ROLE PERM...`. agentctl never invents ids: for AWS, an unused service such as `ec2` is only linked to `ec2:*` or `ec2:Action` entries in the role's `actions`, and a managed policy is never suggested. Suggestions are held back when they would mislead: a binding younger than `--since` hasn't had time to use everything, so it gets no suggestions; when nothing in a role was used, you are pointed to `agentctl unbind` instead of emptying a role other agents may share; and unused permissions that come from managed policies are named in a note, since they can't be removed one by one. Remember that `role remove` changes the role for every agent bound to it. AWS keeps 400 days of access data, so a longer `--since` prints a warning. It is a report, so the exit code is 0 even when permissions are unused. A binding whose module cannot report (all but AWS and plugins declaring `usage`) prints `not supported for <module>`, and a failing binding prints its error without stopping the others. See [the AWS module](modules/aws.md#unused-permissions) for where the data comes from.

### Time-boxed bindings

```sh
agentctl bind reviewer s3-reader --for 4h        # also 30m, 2d, 1d12h
agentctl bind reviewer s3-reader --until 2026-12-31T18:00:00Z
agentctl expire --dry-run                         # list what has expired
agentctl expire -y                                # remove it (run this from cron or CI)
```

`--for` and `--until` are mutually exclusive, must be in the future and at most 90 days away. Binding again with one of them renews the expiry, and `--permanent` removes it; binding again without them leaves it as it is. An expired binding is not renewed by a plain `bind`: pass `--for`, `--until` or `--permanent`, or remove it with `agentctl expire`. `sync` skips expired bindings. `role update` checks only permissions the update adds, so a role saved earlier with `--no-check` can still be edited. `agentctl perms` and `agent show` print `expires in 3h12m` or `EXPIRED` next to the role. See [concepts](concepts.md#expiring-bindings) for what is enforced and when.

### Credentials left on disk after `unbind` and `expire`

After `unbind` (and once per affected agent after `expire`) agentctl cleans the agent's local credentials folder so the role's files and env vars do not linger. If the agent is not running, the credential files and `credentials.env` are deleted with no cloud call; the next `agent start` or `creds --write` issues them again. If it is running, the folder is rewritten from its remaining bindings; if that fails, a warning names the agent and suggests `agentctl creds AGENT --write`. `control-token` is never touched, and the step is skipped after a Ctrl-C. Tokens that were already issued are not revoked: they stay valid until they expire on their own.

### Ctrl-C during a change

`bind`, `unbind`, `sync`, `expire`, `agent delete` and `orphan purge` do not cancel a cloud call half way, because that could leave a created resource out of the state. The first Ctrl-C (or SIGTERM) prints `finishing the current step ...; press Ctrl-C again to abort` and lets the running step finish and be recorded. `sync` and `expire` then stop before the next binding. This applies to the command line only; the TUI does not hold interrupts. A second Ctrl-C exits at once with code 130 and can leave a just-created resource out of the state, so use it only when the step is stuck.

## Credentials

| Command | |
|---|---|
| `agentctl creds AGENT` | print credentials as shell exports (`--format env\|dotenv\|json`, `-m`, `--write`) |
| | `creds --write` writes the files for the bindings that succeeded and keeps a failed role's previous files; `credentials.env` is rebuilt from the succeeded bindings only. If any binding failed it says so and exits non-zero. |
| `agentctl run AGENT -- COMMAND...` | run one command with the agent's credentials |
| `agentctl refresh` | re-issue credential files for running agents (`--every 15m`) |
| `agentctl serve` | run the control server agents clock in to (Unix socket in `.agentctl/`; `--listen ADDR` adds a TLS listener); see [clock-in](clock-in.md) and [remote agents](remote-agents.md) |
| `agentctl serve ca` | print the CA certificate and fingerprint that remote clients pin |
| `agentctl heartbeat` | from inside an agent: send a heartbeat (`--state`, `--task`, `--every`) |
| `agentctl launch NAME --kind claude-code\|codex\|byok` | create, bind `--role`s and start a managed agent; see [managed agents](managed-agents.md) |
| `agentctl provider set\|list\|remove NAME` | LLM provider keys (anthropic, openai, openrouter) in the encrypted state |
| `agentctl chat AGENT` | talk to a running agent through `serve`: interactive, or `-m TEXT` for one message and `--wait 60s` to print the first reply; see [chat](chat.md) |
| `agentctl inbox` | from inside an agent: print new operator messages (`--wait 25s`, `--json`); remembers the last seen id |
| `agentctl reply TEXT` | from inside an agent: send a message to the operator (`-` reads stdin) |

## Modules, audit, UI

| Command | |
|---|---|
| `agentctl module list` / `info MODULE` | built-in and plugin modules, their config and role spec keys |
| `agentctl module connections MODULE` | the module's connections; `★` marks the default on this machine (`--json` too) |
| `agentctl module connect MODULE` | connect an account, cluster or project. In a terminal it shows what the module found as a numbered list; for scripts `--pick ID[=NAME]` (repeatable) and `--manual KEY=VALUE`. A candidate that runs a program or login needs `--consent ID`; `--yes` never implies it. Each pick is checked first (AWS: STS must report the profile's account) |
| `agentctl module disconnect MODULE CONNECTION` | remove a connection; refused while a role uses it, naming the roles |
| `agentctl module default MODULE [CONNECTION]` | show or set the default connection on this machine (`--clear` forgets it). Stored per machine and workspace, never in `agentctl.yaml` |
| `agentctl doctor` | check identity, workspace, modules and runtimes (see [Doctor](#doctor)) |
| `agentctl audit` | audit log (`--agent`, `--limit`, 0 for all) |
| `agentctl tui` | the interactive UI (also `agentctl` with no arguments in a terminal); outside a workspace it opens the first-run wizard |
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
info  version            agentctl v0.4.0, state format 3
```

| Check | What it looks at |
|---|---|
| identity | the identity file (`AGENTCTL_IDENTITY_FILE`) or `AGENTCTL_IDENTITY` loads; on Unix the file is not readable by group or others (`chmod 600`) |
| workspace | the workspace is found, the state decrypts with your key, validates, and your key is in the recipient list; shows the counts; warns when `.agentctl/` is not git-ignored in a git repo, and about expired bindings (`agentctl expire`), incomplete bindings (bind again) and orphans (`agentctl orphan list`) |
| module NAME | one cheap authenticated read per built-in module that has a `modules.NAME` entry in `agentctl.yaml` or is used by a role, plus every discovered plugin; 10 seconds each, all at once. AWS: STS GetCallerIdentity (prints account and ARN); GCP: read the project's IAM policy; GitHub: `GET /app` with the App key (PAT roles are checked when bound); Kubernetes: `GET /version` for the server version, then a SelfSubjectAccessReview, which proves the credentials work (`/version` alone answers without them) and warns if they can't create service accounts. Plugins that declare the `check` capability run it; others are only checked for answering `info`. Untrusted workspace plugins are reported and never run |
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
| `AGENTCTL_CACHE_DIR` | cache folder for catalogues (also holds `defaults.json` when `AGENTCTL_CONFIG_DIR` is unset, so test setups stay isolated) |
| `AGENTCTL_CONFIG_DIR` | folder of `defaults.json`, the default connection of each module on this machine (else the user config folder) |
| `AGENTCTL_DOCKER` | docker-compatible binary to use (e.g. `podman`) |
| `AGENTCTL_CONTROL_CA`, `AGENTCTL_CONTROL_CA_SHA256` | inside an agent: the pinned CA (PEM file, or its SHA-256) for a `tls://` control URL; see [remote agents](remote-agents.md) |

## Regenerating the reference

```sh
go run ./docs/gen docs/reference
```
