# agentctl

agentctl keeps track of the AI agents you run (Claude Code, your own agents, or any program that holds keys) and gives each one its own cloud identity. Every agent gets its own IAM role, GCP service account, GitHub App token or Kubernetes ServiceAccount, built from reusable roles you define once. Credentials are short-lived and issued per agent. Each agent can run in its own sandbox, a Docker container or a local process. State lives in an age-encrypted file that a team can keep in git.

```console
$ agentctl agents
NAME      KIND         STATUS   RUNTIME  MODULES            ROLES  ID
reviewer  claude-code  running  local    github,kubernetes  2      ag_053e96b3
indexer   custom       created  none     gcp                1      ag_51a3a524

$ agentctl bind indexer bq-writer
Plan: bind indexer to bq-writer
  + create  service account ag-indexer--bq-writer@proj-1.iam.gserviceaccount.com  (project proj-1)
  + attach  roles/bigquery.dataEditor  (project proj-1)
Apply these changes? [y/N] y
Bound indexer to bq-writer.

$ agentctl agent show reviewer
Agent      reviewer (ag_053e96b3)
Kind       claude-code
Status     running
...
[GITHUB]
  role repo-ci
    - repo: acme/api
    - repo: acme/web
    - permission: contents=read
    - permission: pull_requests=write

[KUBERNETES]
  role pod-reader
    - service account: default/agentctl-reviewer via ClusterRole view
    - get,list,watch on pods,services,configmaps (core) in ns default
```

Run `agentctl` with no arguments in a terminal to open the TUI: a list of agents, a tab per provider showing what each agent can do, and a searchable catalogue of every permission a module can grant.

## Install

On Linux or macOS, one line:

```sh
curl -fsSL https://raw.githubusercontent.com/Enforc3rr/agentctl/main/install.sh | bash
```

It downloads the release binary for your OS and CPU, checks it against the release's `checksums.txt`, and installs it to `/usr/local/bin` if you can write there, otherwise `~/.local/bin`. If there is no release yet, it builds from source with `go install` (needs Go 1.27+). Settings: `AGENTCTL_VERSION=v0.1.0` pins a version, `AGENTCTL_INSTALL_DIR=...` picks the directory, `AGENTCTL_FROM_SOURCE=1` always builds from source. Read the script first if you prefer: it is short.

With Go 1.27 or newer:

```sh
go install github.com/Enforc3rr/agentctl/cmd/agentctl@latest
```

Release binaries for Linux, macOS and Windows (amd64 and arm64) are attached to each GitHub release, built by `.goreleaser.yaml`.

From source:

```sh
git clone https://github.com/Enforc3rr/agentctl
cd agentctl
make build        # bin/agentctl and bin/fakecloud
```

Docker is optional. You only need it for agents that use the `docker` runtime.

## Quick start

```sh
mkdir fleet && cd fleet
agentctl init --member alice           # creates agentctl.yaml, state.age and your key

# Tell the AWS module where to work (your own AWS credentials are used to manage IAM)
agentctl config set modules.aws.region us-east-1

# An agent that runs as a local process
agentctl agent create reviewer --kind claude-code --runtime local --cmd ./run-reviewer.sh

# A reusable role, then give it to the agent
agentctl catalog aws s3 get                         # search what can be granted (the first AWS search downloads a big action list)
agentctl role create s3-reader -m aws \
  --set 'managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]'
agentctl bind reviewer s3-reader                    # shows the plan, asks, applies

agentctl role add s3-reader s3:ListBucket          # tweak one permission, no spec rewrite
agentctl perms reviewer                             # what can it do?
agentctl unused reviewer                            # which permissions has it not used in 90 days? (AWS)
agentctl agent start reviewer                       # fresh STS credentials, then start
agentctl run reviewer -- aws sts get-caller-identity
```

[docs/getting-started.md](docs/getting-started.md) walks through the same flow for every module, with a fake cloud so you can try it without real accounts.

## Concepts

- **Workspace.** A folder with `agentctl.yaml` (config and the team's public keys, safe to commit) and `state.age` (agents, roles, bindings, secrets and the audit log, encrypted with [age](https://age-encryption.org) to every team member). Per-machine files such as credential folders and logs go in `.agentctl/`, which is gitignored.
- **Agent.** A name, a kind (`claude-code`, `custom`, `process` or any label) and a runtime.
- **Role.** A named bundle of permissions for one module, for example "read the reports bucket in the prod account". Roles exist on their own and outlive agents.
- **Binding.** Gives one agent one role. Binding creates what the agent needs in the cloud (an IAM role, a service account, a RoleBinding) and records it.
- **Orphan.** When you delete an agent or unbind a role, agentctl asks whether to delete the cloud resources or keep them. Kept resources become orphans that a new agent can take over with `bind --adopt`, or that you can remove later with `orphan purge`.
- **Module.** A provider such as AWS, GCP, GitHub or Kubernetes. Anyone can add one: a module is any executable named `agentctl-module-<name>` that speaks a small JSON protocol.
- **Runtime.** Where the agent runs: `local` (a detached process), `docker` (one container per agent) or `none` (it runs elsewhere and only fetches credentials).

More in [docs/concepts.md](docs/concepts.md).

## Modules

| Module | What a binding creates | Credentials the agent gets |
|---|---|---|
| [aws](docs/modules/aws.md) | An IAM role per agent and role, in any account of your Organization, with managed and inline policies | STS session in a shared credentials file (`AWS_PROFILE`, `AWS_SHARED_CREDENTIALS_FILE`) |
| [gcp](docs/modules/gcp.md) | A service account per agent and role, plus project IAM bindings | Access token (`CLOUDSDK_AUTH_ACCESS_TOKEN`, `GOOGLE_OAUTH_ACCESS_TOKEN`) |
| [github](docs/modules/github.md) | Nothing for App auth (tokens are minted per run); checks the PAT for PAT auth | `GITHUB_TOKEN` and `GH_TOKEN`, limited to the role's repos and permissions |
| [kubernetes](docs/modules/kubernetes.md) | A ServiceAccount per agent, a Role or ClusterRole reference, and a RoleBinding | A kubeconfig with a TokenRequest token (`KUBECONFIG`) |
| plugins | Whatever the plugin does | Whatever the plugin returns ([writing a module](docs/writing-a-module.md)) |

## Documentation

- [Getting started](docs/getting-started.md)
- [Concepts and lifecycle](docs/concepts.md)
- [CLI overview](docs/cli.md) and the generated [command reference](docs/reference/README.md)
- Modules: [AWS](docs/modules/aws.md), [GCP](docs/modules/gcp.md), [GitHub](docs/modules/github.md), [Kubernetes](docs/modules/kubernetes.md)
- [Writing a module](docs/writing-a-module.md)
- [Runtimes and credentials](docs/runtimes.md)
- [Teams and security](docs/team-and-security.md)
- [TUI](docs/tui.md)
- [Clock-in (heartbeats)](docs/clock-in.md)
- [Chat with agents](docs/chat.md)
- [Managed agents](docs/managed-agents.md): launch Claude Code, Codex or a built-in BYOK agent (Anthropic, OpenAI, OpenRouter) as supervised subprocesses
- [Testing](docs/testing.md)
- [Roadmap](docs/roadmap.md)

## Status

Phase 1 is done: the registry, per-agent sandboxes, the four built-in modules, plugins, the TUI and the encrypted team workspace. The built-in modules are tested against fakes of the GCP, GitHub and Kubernetes APIs and against moto for AWS. They have not yet been run against real GCP, GitHub or Kubernetes accounts, so expect rough edges there and please open issues.

Phase 2 adds liveness and conversation: agents clock in to agentctl with heartbeats so you can see which ones are active, and you can chat with a running agent from the TUI (`c` on the agent screen) or with `agentctl chat`. See [docs/roadmap.md](docs/roadmap.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## Licence

MIT. See [LICENSE](LICENSE).

## Working on agentctl

Run `make setup`, then read [AGENTS.md](AGENTS.md) (for people and AI coding agents alike) and [CONTRIBUTING.md](CONTRIBUTING.md). Every pull request has a plan in [docs/plans/](docs/plans/README.md).
