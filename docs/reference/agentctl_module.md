# agentctl module

List modules and see their config and role spec

Aliases: modules

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl module commands`](agentctl_module_commands.md) List the command sets a module lets a managed agent run, with the exact commands
- [`agentctl module connect`](agentctl_module_connect.md) Connect an account, cluster or project to a module
- [`agentctl module connections`](agentctl_module_connections.md) List a module's connections; the default on this machine is marked
- [`agentctl module default`](agentctl_module_default.md) Show or set the connection used when nothing names another (this machine only)
- [`agentctl module disconnect`](agentctl_module_disconnect.md) Remove a connection (refused while a role uses it)
- [`agentctl module info`](agentctl_module_info.md) Show a module's config keys and role spec keys
- [`agentctl module list`](agentctl_module_list.md) List built-in and plugin modules
- [`agentctl module trust`](agentctl_module_trust.md) Allow a plugin from the workspace modules/ folder to run on this machine

See also: [`agentctl`](agentctl.md)
