# agentctl agent schedule

Show or change how often a managed agent repeats its task

Without flags, shows the schedule. With flags, changes it; a running agent
picks the change up at once. The task (--task at create or launch) is what each
run does. A fresh session (the default) starts a new conversation every run and
never touches the chat session; "same" continues it.

```
agentctl agent schedule NAME [flags]
```

## Examples

```
  agentctl agent schedule vm-monitor
  agentctl agent schedule vm-monitor --every 5m
  agentctl agent schedule report --at 08:30 --days weekdays --session fresh
  agentctl agent schedule vm-monitor --pause
  agentctl agent schedule vm-monitor --off
```

## Flags

```
      --at string        repeat at this local time, HH:MM
      --days string      with --at: weekdays, e.g. mon,tue or weekdays
      --every string     repeat at this interval, 1m to 7d (5m, 1h, 1d)
      --off              remove the schedule
      --pause            stop scheduled runs until --resume
      --resume           resume a paused schedule
      --session string   fresh (a new session each run) or same (continue the chat session)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
