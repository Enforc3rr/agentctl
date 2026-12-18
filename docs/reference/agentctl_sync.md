# agentctl sync

Re-apply bindings so the cloud matches each role's current spec

Plans every binding and, after you confirm, applies the changes so the cloud
matches each role's current spec.

With --check nothing is applied, asked or written: it only reports which
bindings drifted. Exit code 0 means everything is in sync, 2 means drift (or
an incomplete binding), 1 means a binding could not be checked. Use it in CI
or cron.

```
agentctl sync [flags]
```

## Flags

```
      --agent string   only bindings of this agent
      --check          only report drift (read-only); exit 2 if the cloud differs from the roles
      --role string    only bindings of this role
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
