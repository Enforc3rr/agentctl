# agentctl alert defaults

Show or change where each level goes, for agents that set nothing of their own

Without flags, shows the defaults. A route is chat (a message in the agent's chat
and the mark in the agents list), webhook names, both separated by a comma,
or none (the transcript only). Built in: ok none; warning chat; alert chat.

```
agentctl alert defaults [flags]
```

## Examples

```
  agentctl alert defaults
  agentctl alert defaults --alert chat,slack-ops
  agentctl alert defaults --warning chat --remind 12h
```

## Flags

```
      --alert string     where an alert goes (a failed run counts as an alert)
      --ok string        where an ok run goes by default: chat, webhook names (comma separated), none, or inherit
      --remind string    repeat a persisting warning or alert at most this often (6h, 1d), 0 for never, inherit to use the default
      --reset            go back to the built-in defaults
      --warning string   where a warning goes (a run with no level counts as a warning)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl alert`](agentctl_alert.md)
