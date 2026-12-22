# agentctl claude token use

Choose which one agents sign in with when both are stored

When both a Claude token and an Anthropic API key are stored, agentctl asks
once which one Claude Code agents in Docker use, because they are paid by
different people (the token by your Claude plan, the key per use). This sets
that choice without the question.

```
agentctl claude token use subscription|apikey
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl claude token`](agentctl_claude_token.md)
