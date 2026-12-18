# agentctl run

Run a command locally with the agent's credentials

```
agentctl run AGENT -- COMMAND [ARGS...]
```

## Examples

```
  agentctl run reviewer -- aws sts get-caller-identity
  agentctl run reviewer -- claude -p "review the open PRs"
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
