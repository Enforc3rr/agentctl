# agentctl module connect

Connect an account, cluster or project to a module

Shows what the module found on this machine and connects the ones you pick.
Each pick is checked first (for AWS, STS must report the profile's account).
Interactively you tick from a numbered list; in scripts use --pick ID[=NAME]
(repeatable) or --manual KEY=VALUE for an entry the module did not find.
A candidate that runs a program or a login needs --consent ID: --yes never
implies it.

```
agentctl module connect MODULE [flags]
```

## Flags

```
      --consent stringArray   candidate ID that may run a program or a login to be checked (repeatable)
      --manual stringArray    KEY=VALUE of the module's manual form (repeatable)
      --pick stringArray      candidate ID or ID=NAME to connect (repeatable)
      --verbose               print the full error of a failed check
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl module`](agentctl_module.md)
