# agentctl reply

From inside an agent: send a message to the operator (- reads stdin)

Sends TEXT to the operator's chat. Pass - to read the message from standard
input. Messages are limited to 16 KiB; control characters other than newline
and tab are removed.

With --stream the message is read from standard input as it arrives (TEXT is
not given, or is -): the operator sees the text grow while it is written, at
most about four updates a second, and the whole message is sent as the final
message when input ends. Only that final message is stored. It is for script
bridges that pipe a model's output through.

```
agentctl reply [TEXT] [flags]
```

## Examples

```
  agentctl reply "done: 42 files indexed"
  my-tool | agentctl reply -
  my-model --stream | agentctl reply --stream
```

## Flags

```
      --stream   read standard input as it arrives and send it as a reply in progress
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
