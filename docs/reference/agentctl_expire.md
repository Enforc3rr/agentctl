# agentctl expire

Remove bindings whose time is up and delete their cloud resources

Finds every binding made with --for or --until whose expiry has passed, asks
for confirmation, and unbinds each one, deleting the cloud resources made for it.
Credentials stop being issued at expiry, but the cloud resources stay until
this command runs: run it from cron or CI (agentctl expire -y).

```
agentctl expire [flags]
```

## Examples

```
  agentctl expire --dry-run
  agentctl expire -y
```

## Flags

```
      --dry-run   only list the expired bindings
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
