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

To have agentctl run the agent for you (Claude Code or Codex, no bridge script needed), see [managed agents](managed-agents.md): `agentctl launch NAME --kind claude-code`. Chat needs `agentctl serve` running for those too.

## For the operator

```sh
agentctl chat AGENT                  # history, then type lines; replies print as they arrive (Ctrl-D leaves)
agentctl chat AGENT -m "text"        # send one message and exit
agentctl chat AGENT -m "text" --wait 60s   # also wait for the first reply and print it
```

If the agent streams its reply (managed agents do, see below), then on a terminal the text is printed as it is written and the line is finished when the final message lands, without printing it twice. When standard output is not a terminal, or with `--json`, only final messages are printed, as before. The TUI pane shows the reply in progress under a `writing...` header with a still cursor (it does not blink, so it is the same with animations off).

When input ends while a reply is still outstanding (Ctrl-D, or `echo hi | agentctl chat x`), the interactive mode waits for it, up to `--wait` (default 60s). `-m ""` and messages over 16 KiB are errors.

`--wait` makes it scriptable: the reply text goes to standard output (`--json` gives `{"replies": [...]}`), and the exit status is 1 if no reply arrives in time. `AGENT` is a name or an id. If `agentctl serve` is not running you get `agentctl serve is not running for this workspace`. A message to an agent that is stopped is stored and delivered when the agent next reads its inbox.

In the TUI, `c` on the agent detail screen opens the pane: the history, then a text input. `enter` sends, `esc` closes the pane. Replies appear as they arrive. If `serve` is not running the pane says so and keeps retrying every 2 seconds.

## For the agent

An agent is anything that can speak the protocol below, or call two commands.

```sh
agentctl inbox [--wait 25s] [--json]   # print new operator messages
agentctl reply "text"                  # send a message (use - to read stdin)
agentctl reply --stream                # read stdin as it arrives: show it growing, then send it
```

`reply --stream` is for script bridges: it reads standard input incrementally and sends what it has read as `chat.delta` requests (at most about four a second), then, at end of input, the whole text as the final message (the same limits and cleaning as `reply -`). If reading fails, or the text is over 16 KiB, a final message is still sent so the reply does not linger (the text so far plus an `[interrupted]` note, or the text cut at 15000 bytes) and the command reports the error. Piping a model's streaming output into it is enough: `my-model --stream | agentctl reply --stream`.

The server remembers, per agent, how far it has delivered (a "delivered up to" mark kept next to the conversation), so `inbox` needs no state of its own and each message is printed once. Nothing is kept in the credentials folder, so `agentctl refresh`, stop, start or unbind never makes `inbox` replay old messages. Delivery is at most once: a message counts as delivered when `inbox` prints it, so one lost to a crash right afterwards is not offered again. `--wait` holds the call for up to 30 seconds until a message arrives. Plain output is the texts separated by a blank line; `--json` prints one `{id, time, from, text}` object per line. Both commands read the same two variables as `agentctl heartbeat`.

Reference clients, all short and meant to be copied:

- [`examples/chat/python/agent.py`](../examples/chat/python/agent.py): standard library only, an echo loop with an `answer()` function to replace.
- [`examples/chat/go/main.go`](../examples/chat/go/main.go): the same in Go.
- [`examples/chat/claude-code/run.sh`](../examples/chat/claude-code/run.sh): a bash loop that pipes each message to `claude -p` on stdin (so a message starting with `-` is never an option), continues the session after the first message, keeps claude's stderr in a log file instead of the chat, cuts replies at 15000 bytes and does not retry a failed run. A starting point; read the comments about permissions first.

## Protocol

Newline-delimited JSON over the Unix socket (or, for agent requests only, the TLS listener: [remote agents](remote-agents.md)), one request and one response per line, as for heartbeats.

Agent requests carry the agent's token in `token`. The token can be rotated while the agent runs (`agentctl refresh`, `agentctl agent rotate-token`; see [clock-in](clock-in.md)): read it from the file in `AGENTCTL_AGENT_TOKEN_FILE` on every request instead of caching it, and use `AGENTCTL_AGENT_TOKEN` only when there is no file. The old token still works for `clock_in.token_grace` (10 minutes by default) after a rotation; `agentctl refresh --no-rotate` avoids rotating. The conversation is the one of the agent the token belongs to; a request cannot name another.

```
-> {"type":"recv","token":"...","after":"12","wait":"25s"}
<- {"ok":true,"messages":[{"id":"13","time":"2026-12-12T10:00:00Z","from":"operator","text":"status?"}]}
<- {"ok":true,"messages":[]}                       (nothing new within wait)

-> {"type":"send","token":"...","text":"all good"}
<- {"ok":true,"id":"14"}
```

- `recv` returns operator messages with an id greater than `after`. With an empty `after` it resumes from the server's delivery mark, so a restarted agent gets only what it has not seen; the mark moves up to the last message returned. It is a long poll: if there is nothing new the server holds the request for up to `wait` (a Go duration such as `25s`; default 0, maximum 30s) and wakes as soon as a message arrives. You may keep `after` as the id of the last message you handled (as the examples do), or send it empty every time.
- Ids are numbers as strings, growing by one per message in a conversation.
- Reset: if `after` is newer than anything stored (the conversation was deleted or replaced), the answer holds everything stored plus `"reset":true`, once. Continue from the last id in it (or, if the list is empty, from an empty `after`); asking again with the old cursor is not needed and the CLI and TUI do not.
- Only `recv` and `chat.history` wait. A `wait` on any other request is ignored.

Operator requests carry the operator token in `operator` instead of `token`, and name the agent in `agent` (name or id):

```
-> {"type":"chat.send","operator":"...","agent":"echo","text":"hello"}
<- {"ok":true,"id":"15"}

-> {"type":"chat.history","operator":"...","agent":"echo","after":"15","wait":"25s"}
<- {"ok":true,"messages":[ ... both directions ... ]}
```

`chat.history` also long-polls, so a client sees replies live: call it again with `after` set to the last id it got.

### Streaming a reply in progress

An agent may show the operator a reply while it is being written. This is optional: an agent that never sends deltas behaves exactly as before.

```
-> {"type":"chat.delta","token":"...","stream":"r1","text":"Hello wor"}
<- {"ok":true}
-> {"type":"chat.delta","token":"...","stream":"r1","text":"ld, "}
-> {"type":"send","token":"...","stream":"r1","text":"Hello world, done."}     (the final message, as today)
```

- `stream` is an id of the agent's choosing (letters, digits, `_`, `-`, at most 64), the same for the deltas and the final `send` of one reply. `text` is appended to the reply so far. `"reset":true` discards the text so far first (used when a model starts its answer over, for example after a tool call).
- The server keeps one in-progress reply per agent, **in memory only**: it is never written to the `.jsonl`, the history, the inbox or the audit log. The final message is stored exactly as before, and any agent `send` ends the agent's in-progress reply (with the same id or not). A delta of a stream id that has already ended is ignored; the server remembers the last 8 ended ids per agent, so a late delta of an earlier reply cannot replace the current one.
- Limits: the text of one stream is capped at 16 KiB (the rest is dropped), there is one stream per agent, and a stream with no update for 2 minutes is dropped by a timer, which also wakes the readers. Control characters are removed from deltas as from messages; spaces at the edges are kept.
- The operator reads it with `chat.history` and `"live":true`: the answer then also holds `"stream":{"id","seq","text"}`, the whole reply so far (`seq` grows with every update). To wait for the next change, send the poll again with `"stream":"<id>"` and `"seq":<n>` of what you have (empty and 0 for none); the poll returns at once if the stream differs, when a delta lands, when the stream ends, or at `wait` (the answer always carries the current stream, so an absent `stream` means none). Without `live` a poll ignores streams, so old clients are unchanged.
- Flood protection: deltas are applied as they come (the text is bounded by the cap), but readers are woken at most about 10 times a second per agent, so an agent sending deltas faster is coalesced, not dropped; the text a reader gets is always the whole reply so far.
- Deltas are short requests: they take no poll slot. A live poll uses the same operator slot as a plain `chat.history`; each delta makes it return and be sent again, so a reader makes about as many requests per second as the agent sends deltas (managed agents send at most about 4). Nothing about the 12 agent and 4 operator slots changes.
- Streaming is best effort: if a delta cannot be delivered, the agent stops streaming that reply and sends the final message as usual.

Errors are `{"ok":false,"error":"..."}`: `unauthorized` (wrong, revoked or wrong-kind token; the connection is closed), `agent "x" not found`, `message too long (max 16 KiB)`, `message is empty`, `bad stream id`, `bad wait`, `too many waiting requests`.

## Storage

One file per agent: `.agentctl/chat/<agent-id>.jsonl`, mode 0600 in a 0700 folder, append-only, one `{id, time, from, text}` per line, plus `<agent-id>.mark` (the delivery mark). A file past 1 MiB is rotated: it becomes `<agent-id>.1.jsonl` (one old generation is kept) and the new file starts with the last 200 messages (at most 256 KiB), so recent history stays readable and ids continue. `serve` keeps the parsed file in memory, so a poll does not read the disk. A line left half-written by a crash is cut off when the file is first used, and ids come from valid lines only. `from` is `operator` or `agent`. Text is limited to 16 KiB; control characters other than newline and tab are removed. Files are per machine: they are not in the shared state, not encrypted (the folder is user-only, like heartbeats and credentials), and not synced. `agentctl init` already git-ignores `.agentctl/`. Deleting an agent deletes its conversation. Deleting an agent from another process removes the files under the same lock file (`chat.lock`). Message bodies are never written to the audit log or to standard error.

## The operator token

`agentctl serve` makes a random 32-byte token on every start and writes it to `.agentctl/operator-token` (mode 0600); only its SHA-256 stays in memory, and the file is removed when `serve` stops. If `serve` is killed (SIGKILL, power loss) the file stays behind; it is then stale, and `agentctl chat` reports `unauthorized`/`not running` until the next `serve` start replaces it. `agentctl chat` and the TUI read it from there. An agent token cannot call operator requests and the operator token cannot call agent requests; both get `unauthorized`.

## Security notes

- Same-user caveat, as for clock-in: any process running as your user can read `operator-token` and the agents' `control-token` files, so it can read and write any conversation. The tokens keep other users and agents that do not share your user (a container, another account) apart, they are not a sandbox against code running as you. Treat chat as a convenience channel; do not put secrets in it.
- On Windows file modes do not restrict the socket or the files; access depends on the folder's ACL.
- Limits: 64 KiB per request line, 16 KiB per message, a wait of at most 30 seconds. Held requests (`recv`, `chat.history`) have their own slots: an agent holds at most one (a new `recv` from the same agent replaces its older one, so a restarted agent is not blocked by its own dead poll), agents together at most 12, and the operator has 4 reserved slots (the oldest gives way to a new one), so an agent cannot lock the operator out of `chat.history`. Held requests also count against the 64 connections; an agent that opens many connections can still crowd out others briefly (see the same-user caveat). A held request ends at its wait, when replaced, or when `serve` stops. A client that disconnects is not noticed until then, because a half-close (a client that sent its request and shut down writing, like `nc -U`) must still get its answer.
- A conversation file is bounded by rotation (above), so an agent cannot fill the disk through chat.
- Text is stored and shown with control characters, bidi overrides and zero-width characters removed, so a message cannot move the cursor, inject escape sequences or reorder text on screen.
- Messages from an agent are untrusted input. If you feed operator messages to a model (as the Claude Code wrapper does), anyone who can write the socket can prompt it.

## Alert messages

A scheduled agent's [alerts](alerts.md) arrive in its conversation as messages that start with `[alert]` and carry the kind `alert`. Only the host process writes them (the operator request `chat.alert`, or straight into the conversation file when serve is down); an agent cannot send one. They show in the TUI chat like any message. `agentctl chat` shows an alert as "agentctl alert for NAME" and, when waiting for a reply, prints it to stderr and keeps waiting: an alert is never taken for the reply. An agent's own message that starts with `[alert]` is stored with a label in front and has no alert kind.

## Not yet

- Docker agents chat over the opt-in TLS listener, with `agentctl inbox` and `reply` from inside the container ([remote agents](remote-agents.md)). The operator side (`agentctl chat`, the TUI) stays on the local socket. Agents on other machines arrive with enrolment (Phase 3 part 3).
- No attachments, delivery receipts or message editing. Partial replies are shown but not stored: a reply that never gets its final message is lost when the stream expires.
- Only one rotated generation is kept; there is no time-based retention.
- No notification in the agents list when an agent has an unread reply.
