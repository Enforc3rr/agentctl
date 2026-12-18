# agentctl role remove

Remove permissions from a role (then run `agentctl sync`)

Remove single permissions from a role. A permission the role does not have is an
error. GitHub permissions can be given as name or name:level.

```
agentctl role remove ROLE PERMISSION...
```

Aliases: rm

## Examples

```
  agentctl role remove s3-reader s3:ListBucket
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl role`](agentctl_role.md)
