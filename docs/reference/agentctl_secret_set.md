# agentctl secret set

Store a secret read from stdin (or typed at a hidden prompt)

```
agentctl secret set NAME
```

## Examples

```
  agentctl secret set github-app-key < app.private-key.pem
  agentctl secret set gh-pat-bot
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl secret`](agentctl_secret.md)
