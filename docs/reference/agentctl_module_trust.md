# agentctl module trust

Allow a plugin from the workspace modules/ folder to run on this machine

Plugins in <workspace>/modules/ come from the shared repo, so they do not run
until you have read them and trusted them on this machine. Trust is stored
per machine (.agentctl/trusted-modules.json) with the file's SHA-256; if the
file changes (for example after a git pull) you must trust it again.
Plugins installed on your PATH are always trusted.

```
agentctl module trust NAME
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl module`](agentctl_module.md)
