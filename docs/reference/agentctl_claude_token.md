# agentctl claude token

The stored Claude subscription token

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl claude token remove`](agentctl_claude_token_remove.md) Delete the stored token
- [`agentctl claude token set`](agentctl_claude_token_set.md) Store the token (read from stdin or a hidden prompt)
- [`agentctl claude token status`](agentctl_claude_token_status.md) Say whether a token is stored (never any part of it)
- [`agentctl claude token use`](agentctl_claude_token_use.md) Choose which one agents sign in with when both are stored

See also: [`agentctl claude`](agentctl_claude.md)
