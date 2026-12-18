# agentctl agent rotate-token

Issue a new control token to a running agent

Makes a new control token for a running local agent and writes it to the
control-token file in its credentials folder. Agents that read the file on each
request (agentctl heartbeat, inbox and reply, the managed-agent supervisor, the
examples) switch over without a restart. The old token keeps working for
--grace (default clock_in.token_grace, else 10m), then stops. 'agentctl refresh' does this for every
running agent. A remote agent's file is not ours to write: the rotation is queued and
agentctl serve hands the new token to the agent with its next request, which
stores it in its token file. A stopped agent has no token to rotate.

```
agentctl agent rotate-token NAME [flags]
```

## Flags

```
      --grace duration   how long the old token keeps working (default clock_in.token_grace, else 10m)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
