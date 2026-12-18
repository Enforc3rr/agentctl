# agentctl role

Reusable permission bundles that can be bound to any agent

Aliases: roles

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl role add`](agentctl_role_add.md) Add permissions to a role without rewriting its spec
- [`agentctl role create`](agentctl_role_create.md) Create a role from a spec file or --set pairs
- [`agentctl role delete`](agentctl_role_delete.md) Delete a role that no agent is bound to
- [`agentctl role design`](agentctl_role_design.md) Ask an AI to design least-privilege roles from a plain-words request
- [`agentctl role list`](agentctl_role_list.md) List roles
- [`agentctl role presets`](agentctl_role_presets.md) List the ready-made permission presets for `launch --preset`
- [`agentctl role remove`](agentctl_role_remove.md) Remove permissions from a role (then run `agentctl sync`)
- [`agentctl role show`](agentctl_role_show.md) Show a role's spec and the agents bound to it
- [`agentctl role update`](agentctl_role_update.md) Replace a role's spec (then run `agentctl sync` to apply it to bound agents)

See also: [`agentctl`](agentctl.md)
