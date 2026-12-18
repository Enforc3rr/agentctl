# agentctl role update

Replace a role's spec (then run `agentctl sync` to apply it to bound agents)

```
agentctl role update NAME [flags]
```

## Flags

```
      --description string   new description
      --no-check             do not check permission names against the module's catalogue
      --set stringArray      change one key=value (repeatable)
  -f, --spec-file string     replace the whole spec from this file
      --unset stringArray    remove a key, e.g. --unset permissions or --unset permissions.issues (repeatable)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl role`](agentctl_role.md)
