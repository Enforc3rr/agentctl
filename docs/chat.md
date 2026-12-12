# Chat

Talk to a running agent from the command line or the TUI. Messages travel over the same control socket as [clock-in](clock-in.md) heartbeats and are stored on this machine only.

```
you  --chat.send/chat.history-->  .agentctl/control.sock  -->  agentctl serve  <--recv/send--  agent
                                                                    |
                                                         .agentctl/chat/<agent-id>.jsonl
```

## Quick start

```sh
agentctl serve &                                   # the same server as for clock-in
agentctl agent create echo -- python3 examples/chat/python/agent.py
agentctl agent start echo
agentctl chat echo -m hello --wait 10s             # prints: echo: hello
agentctl chat echo                                 # interactive
```

In the TUI, open an agent and press `c`.

## For the operator

```sh
agentctl chat AGENT                  # history, then type lines; replies print as they arrive (Ctrl-D leaves)
agentctl chat AGENT -m "text"        # send one message and exit
agentctl chat AGENT -m "text" --wait 60s   # also wait for the first reply and print it
```

`--wait` makes it scriptable: the reply text goes to standard output (`--json` gives `{"replies": [...]}`), and the exit status is 1 if no reply arrives in time. `AGENT` is a name or an id. If `agentctl serve` is not running you get `agentctl serve is not running for this workspace`. A message to an agent that is stopped is stored and delivered when the agent next reads its inbox.

In the TUI, `c` on the agent detail screen opens the pane: the history, then a text input. `enter` sends, `esc` closes the pane. Replies appear as they arrive. If `serve` is not running the pane says so and keeps retrying every 2 seconds.

## For the agent

An agent is anything that can speak the protocol below, or call two commands.

```sh
agentctl inbox [--wait 25s] [--json]   # print new operator messages
agentctl reply "text"                  # send a message (use - to read stdin)
```

`inbox` remembers the last message it printed in `chat-cursor` in `AGENTCTL_CREDENTIALS_DIR`, so each message is printed once (at least once if the agent dies between printing and saving). `--wait` holds the call for up to 30 seconds until a message arrives. Plain output is the texts separated by a blank line; `--json` prints one `{id, time, from, text}` object per line. Both commands read the same two variables as `agentctl heartbeat`.

Reference clients, all short and meant to be copied:

- [`examples/chat/python/agent.py`](../examples/chat/python/agent.py): standard library only, an echo loop with an `answer()` function to replace.
- [`examples/chat/go/main.go`](../examples/chat/go/main.go): the same in Go.
- [`examples/chat/claude-code/run.sh`](../examples/chat/claude-code/run.sh): a shell loop that feeds each message to `claude -p ... --continue` and sends the output back. A starting point; read the comments about permissions first.

## Protocol

Newline-delimited JSON over the Unix socket, one request and one response per line, as for heartbeats.

Agent requests carry the agent's token in `token`. The conversation is the one of the agent the token belongs to; a request cannot name another.

```
-> {"type":"recv","token":"...","after":"12","wait":"25s"}
<- {"ok":true,"messages":[{"id":"13","time":"2026-12-12T10:00:00Z","from":"operator","text":"status?"}]}
<- {"ok":true,"messages":[]}                       (nothing new within wait)

-> {"type":"send","token":"...","text":"all good"}
<- {"ok":true,"id":"14"}
```

- `recv` returns operator messages with an id greater than `after` (empty `after`: from the start). It is a long poll: if there is nothing new the server holds the request for up to `wait` (a Go duration such as `25s`; default 0, maximum 30s) and wakes as soon as a message arrives. Keep `after` as the id of the last message you got.
- Ids are numbers as strings, growing by one per message in a conversation. An `after` newer than anything stored (the file was replaced) replays from the start.

Operator requests carry the operator token in `operator` instead of `token`, and name the agent in `agent` (name or id):

```
-> {"type":"chat.send","operator":"...","agent":"echo","text":"hello"}
<- {"ok":true,"id":"15"}

-> {"type":"chat.history","operator":"...","agent":"echo","after":"15","wait":"25s"}
<- {"ok":true,"messages":[ ... both directions ... ]}
```

`chat.history` also long-polls, so a client sees replies live: call it again with `after` set to the last id it got.

Errors are `{"ok":false,"error":"..."}`: `unauthorized` (wrong, revoked or wrong-kind token; the connection is closed), `agent "x" not found`, `message too long (max 16 KiB)`, `message is empty`, `bad wait`, `too many waiting requests`.

## Storage

One file per agent: `.agentctl/chat/<agent-id>.jsonl`, mode 0600 in a 0700 folder, append-only, one `{id, time, from, text}` per line. `from` is `operator` or `agent`. Text is limited to 16 KiB; control characters other than newline and tab are removed. Files are per machine: they are not in the shared state, not encrypted (the folder is user-only, like heartbeats and credentials), and not synced. `agentctl init` already git-ignores `.agentctl/`. Deleting an agent deletes its conversation. Message bodies are never written to the audit log or to standard error.

## The operator token

`agentctl serve` makes a random 32-byte token on every start and writes it to `.agentctl/operator-token` (mode 0600); only its SHA-256 stays in memory, and the file is removed when `serve` stops. `agentctl chat` and the TUI read it from there. An agent token cannot call operator requests and the operator token cannot call agent requests; both get `unauthorized`.

## Security notes

- Same-user caveat, as for clock-in: any process running as your user can read `operator-token` and the agents' `control-token` files, so it can read and write any conversation. The tokens keep other users and agents that do not share your user (a container, another account) apart, they are not a sandbox against code running as you. Treat chat as a convenience channel; do not put secrets in it.
- On Windows file modes do not restrict the socket or the files; access depends on the folder's ACL.
- Limits: 64 KiB per request line, 16 KiB per message, at most 16 requests held open at once (they also count against the 64 connections), a wait of at most 30 seconds. A held request ends when the client disconnects or `serve` stops.
- An agent's text reaches your terminal and the TUI with control characters removed, so a message cannot move the cursor or inject escape sequences.
- Messages from an agent are untrusted input. If you feed operator messages to a model (as the Claude Code wrapper does), anyone who can write the socket can prompt it.

## Not yet

- Docker and remote agents: they have no control variables yet (see [clock-in](clock-in.md)); chat arrives with TCP and TLS.
- No streaming of partial replies, attachments, delivery receipts or message editing.
- No retention or size limit on a conversation file.
- No notification in the agents list when an agent has an unread reply.
