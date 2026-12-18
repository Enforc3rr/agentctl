# agentctl inbox

From inside an agent: print new messages from the operator

Prints the messages the operator sent since the last call, oldest first. The
server remembers how far this agent has been served, so each message is
printed once and nothing is stored in the agent's credentials folder (a
refresh, stop or unbind never replays old messages). A message is counted as
served when it is printed, so one lost to a crash right after is not repeated.
With --wait it holds until a message arrives or the time is up (at most
30s); with nothing new it prints nothing and exits 0. Plain output is the
message texts, one message per paragraph; use --json for one JSON object per
line ({id, time, from, text}). Answer with 'agentctl reply'.

```
agentctl inbox [flags]
```

## Examples

```
  agentctl inbox --wait 25s
  agentctl inbox --json
```

## Flags

```
      --wait duration   wait up to this long (max 30s) for a message
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
