# agentctl agent runs

List the recorded runs of a managed agent (scheduled, chat and first task)

Every turn an agent takes is recorded with a transcript, kept until you delete
it. --delete RUN removes one run, --delete all removes every run (asks first).

```
agentctl agent runs NAME [flags]
```

## Examples

```
  agentctl agent runs vm-monitor
  agentctl agent runs vm-monitor --json --limit 50
  agentctl agent runs vm-monitor --delete all
```

## Flags

```
      --delete all   delete a run by id, or all
      --limit int    show the newest N runs (0: all) (default 30)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
