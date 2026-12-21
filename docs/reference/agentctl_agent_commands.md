# agentctl agent commands

Show or change the module command sets a managed agent may run

Without flags, lists the agent's command sets and their exact commands. With
--allow or --remove, changes them. The rules are worked out when the agent
starts, so a change takes effect at the next start. At access full the agent
has a shell and sets add nothing. Changes are recorded in the audit log.

```
agentctl agent commands NAME [flags]
```

## Examples

```
  agentctl agent commands vm-monitor
  agentctl agent commands vm-monitor --allow gcp:read-vms
  agentctl agent commands vm-monitor --remove gcp:start-stop-vms
```

## Flags

```
      --allow stringArray    allow a command set, MODULE:SET (repeatable)
      --remove stringArray   remove a command set, MODULE:SET (repeatable)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
