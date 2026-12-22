# agentctl claude token set

Store the token (read from stdin or a hidden prompt)

```
agentctl claude token set [flags]
```

## Examples

```
  claude setup-token                       # prints a token after you sign in
  agentctl claude token set                # hidden prompt: paste it
  printf %s "$TOKEN" | agentctl claude token set
```

## Flags

```
      --from-env string   read the token from this environment variable
      --key-stdin         read the token from stdin (the default when stdin is not a terminal)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl claude token`](agentctl_claude_token.md)
