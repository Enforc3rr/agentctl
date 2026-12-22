# agentctl agent

Create, inspect, start, stop and delete agents

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl agent alerts`](agentctl_agent_alerts.md) Show or change where an agent's alerts go; --ack clears its mark
- [`agentctl agent commands`](agentctl_agent_commands.md) Show or change the module command sets a managed agent may run
- [`agentctl agent create`](agentctl_agent_create.md) Register a new agent
- [`agentctl agent delete`](agentctl_agent_delete.md) Delete an agent; asks what to do with the cloud resources made for it
- [`agentctl agent enroll`](agentctl_agent_enroll.md) Issue a one-time join command for a remote agent
- [`agentctl agent keep-running`](agentctl_agent_keep-running.md) Show or set whether an agent is restarted after a crash or a reboot
- [`agentctl agent list`](agentctl_agent_list.md) List agents with status, sandbox and bound modules
- [`agentctl agent logs`](agentctl_agent_logs.md) Print the agent's output
- [`agentctl agent restarts`](agentctl_agent_restarts.md) List the restarts of an agent on this machine, newest first
- [`agentctl agent revoke`](agentctl_agent_revoke.md) Cut an agent's access to agentctl serve now
- [`agentctl agent rotate-token`](agentctl_agent_rotate-token.md) Issue a new control token to a running agent
- [`agentctl agent run-now`](agentctl_agent_run-now.md) Ask a running agent for one scheduled run, now
- [`agentctl agent runs`](agentctl_agent_runs.md) List the recorded runs of a managed agent (scheduled, chat and first task)
- [`agentctl agent schedule`](agentctl_agent_schedule.md) Show or change how often a managed agent repeats its task
- [`agentctl agent show`](agentctl_agent_show.md) Show an agent, its roles and its effective permissions
- [`agentctl agent start`](agentctl_agent_start.md) Issue fresh credentials and start the agent in its sandbox (not for remote agents)
- [`agentctl agent stop`](agentctl_agent_stop.md) Stop the agent and wipe its local credential files
- [`agentctl agent takeover`](agentctl_agent_takeover.md) Start a new agent that takes over from an old, down or stopped one
- [`agentctl agent transcript`](agentctl_agent_transcript.md) Print the transcript of one run
- [`agentctl agent transcripts`](agentctl_agent_transcripts.md) Let one agent read another agent's transcripts (read-only)

See also: [`agentctl`](agentctl.md)
