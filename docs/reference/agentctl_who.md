# agentctl who

Show which roles grant a permission, and which agents hold those roles

Reverse of perms: find the roles that grant PERMISSION and the agents bound to them.
Reads the workspace only, no cloud calls. Matching ignores case; "*" matches any run
of characters on either side, so a role granting s3:* matches s3:GetObject and the
query s3:Get* matches a role granting s3:GetObject. There is no substring match.

```
agentctl who PERMISSION [flags]
```

## Flags

```
  -m, --module string   only this module
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
