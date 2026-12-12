# agentctl reply

From inside an agent: send a message to the operator (- reads stdin)

Sends TEXT to the operator's chat. Pass - to read the message from standard
input. Messages are limited to 16 KiB; control characters other than newline
and tab are removed.

```
agentctl reply TEXT
```

## Examples

```
  agentctl reply "done: 42 files indexed"
  my-tool | agentctl reply -
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
