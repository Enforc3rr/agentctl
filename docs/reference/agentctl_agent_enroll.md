# agentctl agent enroll

Issue a one-time join command for a remote agent

Makes a one-time join token for an agent with runtime remote (create it with
'agentctl agent create NAME --runtime remote') and prints the command to run on
the remote machine: 'AGENTCTL_JOIN_TOKEN=... agentctl join tls://HOST:PORT --ca-sha256 ...'.
Only the token's hash is stored here. It works once, for this agent only, until
--ttl passes (default 15m, at most 24h); enrolling again voids the earlier
unused token. The join replaces any control token the agent already has, which
cuts that agent off, so enrolling such an agent needs --force. The
command goes to stdout and the notes to stderr, so it can be piped or copied.
Send the command over a channel you trust: whoever uses it first becomes the
agent. 'agentctl serve' must run with a network listener (control.listen).

```
agentctl agent enroll NAME [flags]
```

## Examples

```
  agentctl agent enroll builder
  agentctl agent enroll builder --ttl 1h --url tls://build-hub.example.com:7443
  agentctl agent enroll builder --json
```

## Flags

```
      --force          enrol an agent that already has a control token (the join replaces it and cuts that agent off)
      --ttl duration   how long the join token works (at most 24h) (default 15m0s)
      --url string     where the remote machine reaches serve, tls://host[:port] (default: control.tls_hosts or the listen address)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
