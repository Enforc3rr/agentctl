# agentctl init

Create a workspace (agentctl.yaml + encrypted state.age)

Creates a workspace in DIR (default: the current folder). The workspace is
meant to live in a git repo your team shares: agentctl.yaml holds config and
team public keys, state.age holds agents, roles, bindings, secrets and the
audit log, encrypted with age to every team member.

```
agentctl init [DIR] [flags]
```

## Flags

```
      --member string   your name in the team list (default: $USER)
      --name string     workspace name (default: folder name)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
