# agentctl module commands

List the command sets a module lets a managed agent run, with the exact commands

A managed agent at read or edit access has no shell. A module can offer named
sets of commands (for example gcloud compute instances list); you tick the
sets an agent may run with --allow MODULE:SET at 'agent create' or 'launch', or
'agentctl agent commands NAME --allow MODULE:SET'. Anything else is refused.
agentctl runs the commands itself, with no shell, as the agent's own bound role.
A set does not grant cloud permissions: the role must already have them.

```
agentctl module commands MODULE
```

## Examples

```
  agentctl module commands gcp
  agentctl module commands gcp --json
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl module`](agentctl_module.md)
