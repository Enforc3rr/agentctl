# agentctl secret

Secrets kept in the encrypted state (GitHub App keys, PATs, ...)

Aliases: secrets

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl secret list`](agentctl_secret_list.md) List secret names (never values)
- [`agentctl secret remove`](agentctl_secret_remove.md) Delete a secret
- [`agentctl secret set`](agentctl_secret_set.md) Store a secret read from stdin (or typed at a hidden prompt)

See also: [`agentctl`](agentctl.md)
