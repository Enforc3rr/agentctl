# agentctl refresh

Re-issue credential files for all running agents

Short-lived credentials expire (AWS STS defaults to 1 hour). This rewrites the
credential files of every running agent. SDKs that read credential files
(AWS shared credentials, kubeconfig, ...) pick the new ones up. Use --every
to keep doing it, e.g. agentctl refresh --every 15m.

```
agentctl refresh [flags]
```

## Flags

```
      --every duration   repeat at this interval
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
