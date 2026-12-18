# agentctl chat

Talk to a running agent (needs agentctl serve running)

Opens a conversation with an agent through 'agentctl serve'. It prints the
history, then every line you type is sent to the agent and its replies are
printed as they arrive. Press Ctrl-D or Ctrl-C to leave. When input ends (Ctrl-D,
or piped input) while a reply is still outstanding, it waits for it, up to
--wait (default 60s).

With -m it sends one message and exits. Add --wait to wait for the agent's
first reply and print it (exit status 1 if none comes in time).

The agent reads your messages with 'agentctl inbox' (or the recv request, see
docs/chat.md) and answers with 'agentctl reply'. Conversations are stored on
this machine only, in .agentctl/chat/.

```
agentctl chat AGENT [flags]
```

## Examples

```
  agentctl chat indexer
  agentctl chat indexer -m "status?" --wait 60s
```

## Flags

```
  -m, --message string   send this message and exit
      --wait duration    with -m: wait up to this long for the agent's first reply and print it; interactive (default 60s): how long to wait for an outstanding reply after input ends
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
