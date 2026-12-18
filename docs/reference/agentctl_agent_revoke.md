# agentctl agent revoke

Cut an agent's access to agentctl serve now

Removes the agent's control token (the old tokens of a rotation too) and any
unused join token, whatever its runtime, and clears its heartbeat. Its next
request is refused. A running local agent is not stopped (use 'agent stop'), a
remote agent can be enrolled again with 'agent enroll'. Cloud credentials
already issued to it stay valid until they expire. Audited as agent.revoke.

```
agentctl agent revoke NAME
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
