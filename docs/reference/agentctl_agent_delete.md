# agentctl agent delete

Delete an agent; asks what to do with the cloud resources made for it

Stops the agent, removes its local credentials and drops it from the registry.
Roles survive and can be bound to other agents. For the cloud resources made
for this agent (per-agent IAM roles, service accounts, ...) you choose:
  delete  remove them from the cloud
  keep    keep them as orphans that a new agent can adopt (agentctl bind --adopt)
Without --delete-resources or --keep-resources you are asked every time.

```
agentctl agent delete NAME [flags]
```

## Flags

```
      --delete-resources   delete cloud resources
      --keep-resources     keep cloud resources as orphans
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
