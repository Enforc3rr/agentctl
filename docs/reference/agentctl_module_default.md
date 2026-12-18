# agentctl module default

Show or set the connection used when nothing names another (this machine only)

The default is stored per machine and per workspace, never in agentctl.yaml.
The AI panel, the TUI and the CLI all use it when nothing names a connection.
A role created without a connection is pinned to it.

```
agentctl module default MODULE [CONNECTION] [flags]
```

## Flags

```
      --clear   forget the default
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl module`](agentctl_module.md)
