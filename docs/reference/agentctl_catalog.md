# agentctl catalog

Search every permission a module can grant

```
agentctl catalog MODULE [QUERY...] [flags]
```

## Examples

```
  agentctl catalog aws s3 get
  agentctl catalog gcp bigquery
  agentctl catalog github contents
  agentctl catalog kubernetes pods
```

## Flags

```
      --kind string   only this kind (action, policy, role, scope, verb...)
      --limit int     max rows (0 = all) (default 50)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
