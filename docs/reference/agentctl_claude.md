# agentctl claude

Claude sign-in for claude-code agents in Docker

claude-code agents in Docker cannot use your own login (it is on your machine,
not in the container). They sign in with a token you store here, or with an
Anthropic API key (agentctl provider set anthropic).

Make a token with `claude setup-token` (it needs a Claude subscription), then store
it with `agentctl claude token set`. It is kept in the workspace's encrypted state,
like an API key, and goes only into the container that needs it, in a file that
is read once: never into a log or a command line.

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl claude token`](agentctl_claude_token.md) The stored Claude subscription token

See also: [`agentctl`](agentctl.md)
