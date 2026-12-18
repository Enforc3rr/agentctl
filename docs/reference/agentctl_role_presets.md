# agentctl role presets

List the ready-made permission presets for `launch --preset`

Presets are role specs shipped with agentctl, such as "AWS: read everything".
'agentctl launch --preset ID' creates the role (or reuses an identical one) and
binds it with the usual plan and confirmation.

```
agentctl role presets
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl role`](agentctl_role.md)
