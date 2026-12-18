# agentctl team

Manage who can decrypt the workspace state

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl team add`](agentctl_team_add.md) Add a member and re-encrypt the state to them
- [`agentctl team list`](agentctl_team_list.md) List team members
- [`agentctl team remove`](agentctl_team_remove.md) Remove a member and re-encrypt without them

See also: [`agentctl`](agentctl.md)
