# agentctl provider set

Store a provider's API key (read from stdin or a hidden prompt)

```
agentctl provider set NAME [flags]
```

## Examples

```
  agentctl provider set openai            # hidden prompt
  printf %s "$KEY" | agentctl provider set anthropic
  agentctl provider set openrouter --from-env OPENROUTER_API_KEY
```

## Flags

```
      --from-env string   read the key from this environment variable
      --key-stdin         read the key from stdin (the default when stdin is not a terminal)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl provider`](agentctl_provider.md)
