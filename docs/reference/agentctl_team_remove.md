# agentctl team remove

Remove a member and re-encrypt without them

Re-encrypts the state without this member. They can still read old copies
from git history, so rotate any secrets they could see (agentctl secret set).

```
agentctl team remove NAME
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl team`](agentctl_team.md)
