# agentctl creds

Issue short-lived credentials for an agent

Mints fresh credentials for every role the agent holds (AWS STS, GCP
access tokens, GitHub App tokens, Kubernetes service-account tokens).
--format env prints export lines: eval "$(agentctl creds my-agent)"

```
agentctl creds AGENT [flags]
```

## Flags

```
      --format string   env | dotenv | json (default "env")
  -m, --module string   only this module
      --write           only write the credential files to the agent's folder (files of bindings that succeeded are written, a failed role's previous files are kept, exit is non-zero if any binding failed)
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
