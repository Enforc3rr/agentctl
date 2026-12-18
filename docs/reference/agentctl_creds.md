# agentctl creds

Issue short-lived credentials for an agent

Mints fresh credentials for every role the agent holds (AWS STS, GCP
access tokens, GitHub App tokens, Kubernetes service-account tokens).
--format env prints export lines: eval "$(agentctl creds my-agent)"

On a machine joined with 'agentctl join' (a remote agent) run it without an
agent name: it asks the operator's 'agentctl serve' for this agent's own
credentials over the TLS control channel. See docs/remote-agents.md.

```
agentctl creds [AGENT] [flags]
```

## Flags

```
      --agent-dir agentctl join   joined machine: the folder agentctl join wrote; reads its agent.env for what the environment does not set (for credential_process)
      --dir string                joined machine: credentials folder (default: credentials/ next to the token file)
      --format string             env | dotenv | json (on a joined machine also aws-credential-process) (default "env")
  -m, --module string             only this module
      --profile string            joined machine, --format aws-credential-process: the AWS role (profile) to print
      --watch                     joined machine: keep fetching and rewriting the credential files before they expire, and remove them when stopped or revoked
      --write                     only write the credential files to the agent's folder (files of bindings that succeeded are written, a failed role's previous files are kept, exit is non-zero if any binding failed)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
