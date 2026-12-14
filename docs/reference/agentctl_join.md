# agentctl join

Join this machine to an operator's agentctl serve as a remote agent

Run on the remote machine, with the command that 'agentctl agent enroll'
printed on the operator's machine. It connects to tls://HOST:PORT trusting only
the CA you pin (the SHA-256 fingerprint, or the CA certificate in a file),
exchanges the one-time join token for a control token and writes into DIR:

  control-token   the control token (mode 0600)
  control-ca.pem  the pinned CA certificate
  agent.env       AGENTCTL_CONTROL_URL, AGENTCTL_CONTROL_CA, AGENTCTL_AGENT_TOKEN_FILE

DIR defaults to the user config folder: agentctl/agents/<agent name>. It needs
no workspace. Afterwards load agent.env and use 'agentctl heartbeat', 'inbox'
and 'reply'. The join token works once; a refused or replayed token says only
that it is invalid or expired. Joining replaces any control token the agent
already had. An existing token file is never overwritten without --force.

```
agentctl join URL --token TOKEN (--ca-sha256 FP | --ca FILE) [flags]
```

## Examples

```
  agentctl join tls://hub.example.com:7443 --token 3f9c... --ca-sha256 15:a3:...
  agentctl join tls://hub.example.com:7443 --token 3f9c... --ca control-ca.pem --dir ~/agent
```

## Flags

```
      --ca agentctl serve ca          the CA certificate (PEM file, agentctl serve ca) to trust
      --ca-sha256 string              SHA-256 fingerprint of the CA certificate (from the operator, over a channel you trust)
      --dir string                    where to write the token and settings (default: user config folder, agentctl/agents/NAME)
      --force                         overwrite an existing control token in DIR
      --token agentctl agent enroll   the one-time join token from agentctl agent enroll
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
