# agentctl keep-running

Bring agents back after a reboot: install, remove or check the boot service

A managed agent that crashes is brought back by its own host process. After a
reboot nothing is running, so a small service of your own user (not root) is
installed once. It shows exactly what it writes, asks first, and never uses
sudo. Remove it with "agentctl keep-running uninstall".

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl keep-running install`](agentctl_keep-running_install.md) Install the boot service (shows what it writes and runs, asks first)
- [`agentctl keep-running status`](agentctl_keep-running_status.md) Say whether the boot service is installed
- [`agentctl keep-running uninstall`](agentctl_keep-running_uninstall.md) Remove the boot service

See also: [`agentctl`](agentctl.md)
