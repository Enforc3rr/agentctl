# Concepts

## The data model

```mermaid
erDiagram
    AGENT ||--o{ BINDING : has
    ROLE ||--o{ BINDING : "granted through"
    ROLE ||--o{ ORPHAN : "kept resources of"
    MODULE ||--o{ ROLE : defines

    AGENT {
        string id "ag_xxxxxxxx"
        string name
        string kind "claude-code, custom, process, ..."
        string runtime "local, docker, none"
        string status
    }
    ROLE {
        string id "ro_xxxxxxxx"
        string name
        string module "aws, gcp, github, kubernetes, plugin"
        map spec "module-specific"
    }
    BINDING {
        string id "bi_xxxxxxxx"
        map state "what the module created, e.g. role_arn"
    }
    ORPHAN {
        string id "or_xxxxxxxx"
        string former_agent
        map state
    }
```

- **Agent.** One AI agent or program that holds permissions. It has a unique name (lowercase letters, digits and dashes, up to 40 characters), an id that never changes, a kind, a runtime, labels and a description. The id is used for folder names and container names, so you can reuse a name after deleting an agent without any clash.
- **Role.** A reusable bundle of permissions for one module. The spec is module-specific: managed policy ARNs and actions for AWS, IAM roles for GCP, repositories and permissions for GitHub, a namespace and rules for Kubernetes. A role does nothing until it is bound. You can bind one role to many agents.
- **Binding.** One agent holding one role. When you bind, the module creates what that agent needs (for AWS, an IAM role named `agentctl-<agent>-<role>`) and returns a small state map (the role ARN, the account, the policies attached). The state is stored with the binding and handed back to the module on every later call.
- **Orphan.** A binding's state kept after its agent was deleted or the role was unbound with `--keep-resources`. The cloud resources still exist. A new agent can adopt them with `agentctl bind <agent> <role> --adopt <orphan-id>`, or you can delete them with `agentctl orphan purge <id>`. Bindings that created nothing in the cloud, such as GitHub App bindings, do not leave orphans.
- **Secret.** A named value stored in the encrypted state, such as a GitHub App private key or a personal access token. Modules read secrets by name.
- **Audit entry.** Time, actor, action, target and detail for every change. The actor is your name from the team list.

## Lifecycle

```mermaid
flowchart TD
    A[agent create] --> B[bind agent role]
    R[role create] --> B
    B -->|plan shown, confirmed| C[cloud resources created<br/>binding stored]
    C --> D[creds / run / agent start<br/>short-lived credentials]
    D --> D
    C --> E{agent delete<br/>or unbind}
    E -->|delete| F[module removes resources]
    E -->|keep| G[orphan]
    G -->|bind new-agent role --adopt id| C
    G -->|orphan purge id| F
```

1. `agent create` registers the agent. Nothing happens in any cloud.
2. `role create` validates the spec with the module and stores it. Nothing happens in any cloud.
3. `bind` asks the module for a plan (a dry run that reads the live cloud state), shows it, asks for confirmation, then applies it. Binds are idempotent: running `bind` again on an existing binding re-applies the role's current spec, which is how `agentctl sync` works after `role update`.
4. `creds`, `run` and `agent start` ask each module for fresh short-lived credentials. Nothing long-lived is stored for the agent.
5. `agent delete` and `unbind` ask what to do with the cloud resources every time, unless you pass `--delete-resources` or `--keep-resources`.

## Expiring bindings

`bind --for 4h` (or `--until TIME`) gives an agent a role only for a while, so nothing stays granted by default. Two things enforce the expiry:

- After the expiry, `creds`, `run` and `agent start` issue no credentials for that binding and print a warning instead.
- `agentctl expire` finds every expired binding and unbinds it, deleting the cloud resources made for it (IAM role, service account, RoleBinding, and so on). Each removal is written to the audit log as `unbind.expired`.

Nothing runs by itself: **the cloud resources stay until `agentctl expire` runs**, and credentials that were already issued stay valid until their own lifetime ends. Run `agentctl expire -y` from cron or CI, at least as often as you want expired access cleaned up. Bindings last at most 90 days. Expiry is compared with the clock of the machine running agentctl, so keep team machines and CI on NTP.

## Plans

Every change goes through a plan first. A plan is a list of steps, each with an operation:

| Symbol | Op | Meaning |
|---|---|---|
| `+` | create, attach | something will be created or attached |
| `~` | update | something will be changed in place |
| `-` | delete, detach | something will be removed |
| `=` | noop, keep | already as wanted, nothing to do |

If a plan has only `=` steps, `bind` applies it without asking.

## Modules

A module implements six operations: validate a role spec, list its catalogue of grantable permissions, bind, unbind, issue credentials, and list an agent's effective permissions. The four built-in modules are compiled into the binary. Plugins are separate executables found on `PATH` or in the workspace's `modules/` folder, so anyone can add a provider in any language. See [writing-a-module.md](writing-a-module.md).

Module configuration (accounts, endpoints, which secret holds a key) lives in `agentctl.yaml` under `modules.<name>`. `agentctl module info <name>` prints the keys.

## Connections

A module that manages several accounts, clusters or projects has **connections**: AWS accounts, Kubernetes contexts, GCP projects, GitHub organisations. Whether a module has them, and how you add one, is the module's own choice (`agentctl module connections NAME`). They are shared in `agentctl.yaml`. One of them can be the **default on this machine**: stored per machine and per workspace, never in `agentctl.yaml`, because everyone's profiles differ. `agentctl module default aws prod` sets it; Settings › Modules shows it with a ★.

The default is used by everything when nothing names another connection: the AI panel and assistant, the TUI and the CLI. The order is an explicit choice (a role's `account`, `--connection aws=dev`, "use dev" in the AI panel), then the default, then the only connection. A new role is **pinned** to the connection it resolved to (written into its spec), so a teammate with a different default never binds your role in another account. `agentctl module disconnect` refuses while a role uses the connection.

## Runtimes

| Runtime | What `agent start` does | Credentials folder as the agent sees it |
|---|---|---|
| `local` | starts `--cmd` as a detached process, output to `.agentctl/agents/<id>/agent.log` | `.agentctl/agents/<id>/credentials` |
| `docker` | `docker run -d` with `--image` and `--cmd`, credentials folder mounted read-only | `/run/agentctl` |
| `none` | refuses; the agent runs elsewhere and uses `agentctl creds` | `.agentctl/agents/<id>/credentials` |

Details in [runtimes.md](runtimes.md).

## The workspace on disk

```
fleet/
├── agentctl.yaml        # config + team public keys (commit this)
├── state.age            # encrypted state (commit this)
├── modules/             # optional plugin executables (commit if you like)
├── .gitignore           # contains .agentctl/
└── .agentctl/           # this machine only, never committed
    ├── state.lock
    └── agents/<agent-id>/
        ├── agent.log
        ├── docker.env
        └── credentials/
            ├── credentials.env
            ├── aws-credentials
            ├── kubeconfig
            └── ...
```

agentctl finds the workspace by walking up from the current folder, like git does. `AGENTCTL_WORKSPACE` points it somewhere else.
