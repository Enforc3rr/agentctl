# agentctl agent start

Issue fresh credentials and start the agent in its sandbox (not for remote agents)

```
agentctl agent start NAME [flags]
```

## Flags

```
      --agentctl-binary launch --help   Linux agentctl binary for a managed agent in docker (default: see launch --help)
      --container-user string           UID[:GID] a managed agent's container runs as (docker)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
