# agentctl

Manage AI agents, their sandboxes and their cloud permissions

agentctl keeps a registry of AI agents (Claude Code, custom agents, any program
that holds keys), runs each one in its own sandbox (Docker or a local process),
and manages what each agent may do in AWS, GCP, GitHub, Kubernetes and any
plugin module, as reusable roles.

Run with no arguments in a terminal to open the interactive TUI.

```
agentctl
```

## Flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl agent`](agentctl_agent.md) Create, inspect, start, stop and delete agents
- [`agentctl agents`](agentctl_agents.md) List agents (same as `agent list`)
- [`agentctl alert`](agentctl_alert.md) Alerts for scheduled agents: webhooks and the workspace defaults
- [`agentctl assist`](agentctl_assist.md) Ask Claude Code, Codex or a model of your own to deploy an agent or set agentctl up
- [`agentctl audit`](agentctl_audit.md) Show the audit log (who granted what to which agent, when)
- [`agentctl bind`](agentctl_bind.md) Give an agent a role: shows the plan, then creates the cloud resources
- [`agentctl catalog`](agentctl_catalog.md) Search every permission a module can grant
- [`agentctl chat`](agentctl_chat.md) Talk to a running agent (needs agentctl serve running)
- [`agentctl claude`](agentctl_claude.md) Claude sign-in for claude-code agents in Docker
- [`agentctl completion`](agentctl_completion.md) Generate the autocompletion script for the specified shell
- [`agentctl config`](agentctl_config.md) Read and change agentctl.yaml
- [`agentctl creds`](agentctl_creds.md) Issue short-lived credentials for an agent
- [`agentctl doctor`](agentctl_doctor.md) Check your identity, workspace, modules and runtimes
- [`agentctl expire`](agentctl_expire.md) Remove bindings whose time is up and delete their cloud resources
- [`agentctl heartbeat`](agentctl_heartbeat.md) Clock in from inside an agent (needs agentctl serve running)
- [`agentctl image`](agentctl_image.md) Docker images for managed agents
- [`agentctl inbox`](agentctl_inbox.md) From inside an agent: print new messages from the operator
- [`agentctl init`](agentctl_init.md) Create a workspace (agentctl.yaml + encrypted state.age)
- [`agentctl join`](agentctl_join.md) Join this machine to an operator's agentctl serve as a remote agent
- [`agentctl keep-running`](agentctl_keep-running.md) Bring agents back after a reboot: install, remove or check the boot service
- [`agentctl keygen`](agentctl_keygen.md) Create your identity if missing and print your public key
- [`agentctl launch`](agentctl_launch.md) Create, give permissions to and start a managed agent in one step
- [`agentctl module`](agentctl_module.md) List modules and see their config and role spec
- [`agentctl orphan`](agentctl_orphan.md) Cloud resources kept from deleted agents
- [`agentctl perms`](agentctl_perms.md) Show what an agent can do, per module (AWS, GCP, GitHub, ...)
- [`agentctl provider`](agentctl_provider.md) LLM provider API keys for managed agents (anthropic, openai, openrouter)
- [`agentctl refresh`](agentctl_refresh.md) Re-issue credential files for all running agents
- [`agentctl reply`](agentctl_reply.md) From inside an agent: send a message to the operator (- reads stdin)
- [`agentctl role`](agentctl_role.md) Reusable permission bundles that can be bound to any agent
- [`agentctl run`](agentctl_run.md) Run a command locally with the agent's credentials
- [`agentctl secret`](agentctl_secret.md) Secrets kept in the encrypted state (GitHub App keys, PATs, ...)
- [`agentctl serve`](agentctl_serve.md) Run the control server that agents clock in to
- [`agentctl sync`](agentctl_sync.md) Re-apply bindings so the cloud matches each role's current spec
- [`agentctl team`](agentctl_team.md) Manage who can decrypt the workspace state
- [`agentctl tui`](agentctl_tui.md) Open the interactive terminal UI
- [`agentctl unbind`](agentctl_unbind.md) Take a role away from an agent
- [`agentctl unused`](agentctl_unused.md) Show which granted permissions an agent has not used recently
- [`agentctl version`](agentctl_version.md) Print the version
- [`agentctl who`](agentctl_who.md) Show which roles grant a permission, and which agents hold those roles
- [`agentctl whoami`](agentctl_whoami.md) Show your name, key and workspace

