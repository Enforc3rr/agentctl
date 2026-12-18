# agentctl agent

Create, inspect, start, stop and delete agents

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl agent create`](agentctl_agent_create.md) Register a new agent
- [`agentctl agent delete`](agentctl_agent_delete.md) Delete an agent; asks what to do with the cloud resources made for it
- [`agentctl agent enroll`](agentctl_agent_enroll.md) Issue a one-time join command for a remote agent
- [`agentctl agent list`](agentctl_agent_list.md) List agents with status, sandbox and bound modules
- [`agentctl agent logs`](agentctl_agent_logs.md) Print the agent's output
- [`agentctl agent revoke`](agentctl_agent_revoke.md) Cut an agent's access to agentctl serve now
- [`agentctl agent rotate-token`](agentctl_agent_rotate-token.md) Issue a new control token to a running agent
- [`agentctl agent show`](agentctl_agent_show.md) Show an agent, its roles and its effective permissions
- [`agentctl agent start`](agentctl_agent_start.md) Issue fresh credentials and start the agent in its sandbox (not for remote agents)
- [`agentctl agent stop`](agentctl_agent_stop.md) Stop the agent and wipe its local credential files

See also: [`agentctl`](agentctl.md)
