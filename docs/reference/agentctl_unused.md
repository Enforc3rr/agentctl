# agentctl unused

Show which granted permissions an agent has not used recently

Least-privilege help: asks each module which permissions of the agent's roles
were used, and lists the unused ones (never used, or last used before --since)
first. Supported for AWS (IAM service last accessed data; needs
iam:GenerateServiceLastAccessedDetails and iam:GetServiceLastAccessedDetails).
Other modules print "not supported". It is a report: the exit code is 0 even
when permissions are unused.

```
agentctl unused AGENT [flags]
```

## Examples

```
  agentctl unused reviewer
  agentctl unused reviewer --since 30d --json
```

## Flags

```
      --since string   count a permission as unused when not used within this long (30d, 12h) (default "90d")
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
