# agentctl bind

Give an agent a role: shows the plan, then creates the cloud resources

Shows what will change in the cloud, asks for confirmation, then applies it.
Binding again syncs the agent with the role's current spec.
--adopt reuses resources kept from a deleted agent (see agentctl orphan list).
--for or --until time-boxes the binding (at most 90 days): credentials stop at
expiry and `agentctl expire` removes the binding. Binding again with --for or
--until renews it, --permanent removes the expiry; without them an existing
expiry is left as it is, and an expired binding must be renewed explicitly.

```
agentctl bind AGENT ROLE [flags]
```

## Examples

```
  agentctl bind reviewer s3-reader
  agentctl bind reviewer s3-reader --dry-run
  agentctl bind reviewer s3-reader --for 4h
  agentctl bind reviewer s3-reader --until 2026-12-31T18:00:00Z
  agentctl bind new-agent s3-reader --adopt or_1a2b3c4d
```

## Flags

```
      --adopt string   orphan id to reuse
      --dry-run        only show the plan
      --for string     expire the binding after this long (4h, 30m, 2d; max 90d)
      --permanent      remove the binding's expiry
      --until string   expire the binding at this time (RFC3339)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
