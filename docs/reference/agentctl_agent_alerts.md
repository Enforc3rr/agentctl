# agentctl agent alerts

Show or change where an agent's alerts go; --ack clears its mark

Without flags, shows the rules in force for the agent and how its last alert
went. Flags set the agent's own rules; a level it does not set follows the
workspace defaults ("agentctl alert defaults"). --ack marks the agent's runs as
seen, which clears the mark in the agents list.

```
agentctl agent alerts NAME [flags]
```

## Examples

```
  agentctl agent alerts vm-monitor
  agentctl agent alerts vm-monitor --alert chat,slack-ops --warning chat --remind 6h
  agentctl agent alerts vm-monitor --warning inherit
  agentctl agent alerts vm-monitor --ack
```

## Flags

```
      --ack              mark the agent's runs as seen (clears the mark in the agents list)
      --alert string     where an alert goes (a failed run counts as an alert)
      --ok string        where an ok run goes for this agent: chat, webhook names (comma separated), none, or inherit
      --remind string    repeat a persisting warning or alert at most this often (6h, 1d), 0 for never, inherit to use the default
      --reset            remove the agent's own rules: it follows the defaults
      --warning string   where a warning goes (a run with no level counts as a warning)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
