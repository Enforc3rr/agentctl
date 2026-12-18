# agentctl role add

Add permissions to a role without rewriting its spec

Add single permissions to a role: AWS actions (s3:GetObject) and managed policy
ARNs, GCP roles, GitHub permissions as name:level (contents:write replaces
contents:read), or a Kubernetes cluster_role. New names are checked against the
module's catalogue like role create. Then run `agentctl sync` to apply the change
to bound agents. Plugin modules do not support this: use role update.

```
agentctl role add ROLE PERMISSION... [flags]
```

## Examples

```
  agentctl role add s3-reader s3:GetObject s3:ListBucket
  agentctl role add ci contents:write
```

## Flags

```
      --no-check   do not check permission names against the module's catalogue
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl role`](agentctl_role.md)
