# agentctl audit

Show the audit log (who granted what to which agent, when)

```
agentctl audit [flags]
```

## Flags

```
      --agent string   only entries about this agent
      --limit int      last N entries (0 = all) (default 50)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
