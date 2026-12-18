# agentctl refresh

Re-issue credential files for all running agents

Short-lived credentials expire (AWS STS defaults to 1 hour). This rewrites the
credential files of every running agent. SDKs that read credential files
(AWS shared credentials, kubeconfig, ...) pick the new ones up. Use --every
to keep doing it, e.g. agentctl refresh --every 15m.

It also rotates the control token of every running local agent (see
'agentctl agent rotate-token'); the old token works for clock_in.token_grace
(default 10m). Agents must read the token file (AGENTCTL_AGENT_TOKEN_FILE, or
control-token in AGENTCTL_CREDENTIALS_DIR) on every request: a custom agent
that only reads AGENTCTL_AGENT_TOKEN stops working after the grace period.
Pass --no-rotate to leave the tokens alone.

```
agentctl refresh [flags]
```

## Flags

```
      --every duration   repeat at this interval
      --no-rotate        do not rotate control tokens
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
