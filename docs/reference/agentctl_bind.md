# agentctl bind

Give an agent a role: shows the plan, then creates the cloud resources

Shows what will change in the cloud, asks for confirmation, then applies it.
Binding again syncs the agent with the role's current spec.
--adopt reuses resources kept from a deleted agent (see agentctl orphan list).

```
agentctl bind AGENT ROLE [flags]
```

## Examples

```
  agentctl bind reviewer s3-reader
  agentctl bind reviewer s3-reader --dry-run
  agentctl bind new-agent s3-reader --adopt or_1a2b3c4d
```

## Flags

```
      --adopt string   orphan id to reuse
      --dry-run        only show the plan
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
