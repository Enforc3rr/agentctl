# agentctl provider

LLM provider API keys for managed agents (anthropic, openai, openrouter)

Keys are kept in the workspace's encrypted state (state.age), like other
secrets, so everyone who can decrypt the workspace can read them. A key goes
only into the environment of the managed agent that needs it: never into a
file, a log or a command line.

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl provider list`](agentctl_provider_list.md) Show which provider keys are set and when (never any part of the key)
- [`agentctl provider remove`](agentctl_provider_remove.md) Delete a provider's API key
- [`agentctl provider set`](agentctl_provider_set.md) Store a provider's API key (read from stdin or a hidden prompt)

See also: [`agentctl`](agentctl.md)
