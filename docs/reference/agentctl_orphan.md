# agentctl orphan

Cloud resources kept from deleted agents

Aliases: orphans

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl orphan list`](agentctl_orphan_list.md) List kept resources that a new agent can adopt
- [`agentctl orphan purge`](agentctl_orphan_purge.md) Delete an orphan's cloud resources

See also: [`agentctl`](agentctl.md)
