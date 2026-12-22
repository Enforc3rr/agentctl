# Alerts for scheduled agents

A scheduled agent ([Schedules](managed-agents.md#schedules)) ends each run with a level: `ok`, `warning` or `alert`. Alerts decide who is told. Chat gets a message and the agents list a mark; webhooks (Slack, Discord, any URL) get a short message. The rules are per level and per agent, with defaults in Settings › Alerts.

## What goes where

| Level | Default |
|---|---|
| `ok` | transcript only |
| `warning` | chat and the mark |
| `alert` | chat and the mark |
| failed run | counts as `alert` (a broken monitor must not look healthy) |
| run without a level | counts as `warning` |
| credential renewal failing ([#46](plans/0046-credential-renewal.md)) | `alert` once, and once more when it is back |

A route is "chat" (which includes the mark) and any number of webhooks. A level an agent does not set follows the workspace defaults; the defaults follow the built-in table above.

## No message every few minutes

An agent that runs every 5 minutes must not send 288 messages a day. A message goes out when the level changes, again as a reminder while a warning or alert lasts (every 6 hours by default; 10 minutes to 30 days, or `0`/`off`), and once on recovery. The recovery message goes to the route of the level it recovers from. At most 10 messages an hour per agent; after that one "muted" notice and nothing more until the hour is over.

## Webhooks

```
printf %s "$URL" | agentctl alert webhook add slack-ops --kind slack
agentctl alert webhook add pager --kind generic --from-env PAGER_URL
agentctl alert webhook list
agentctl alert webhook test slack-ops          # sends "agentctl test alert"
agentctl alert webhook remove slack-ops        # asks first when something uses it
agentctl alert defaults --warning chat --alert chat,slack-ops --remind 6h
agentctl agent alerts vm-monitor --alert chat,slack-ops --warning inherit
agentctl agent alerts vm-monitor               # rules in force and how the last message went
agentctl agent alerts vm-monitor --ack         # clear the mark
```

Kinds are `slack`, `discord` and `generic` (a JSON body). In the TUI: Settings › Alerts (add a webhook with `a`, test with `t`, remove with `d`; `space` toggles chat and `←/→` picks the webhook), and `a` on an agent's page for its own rules.

**The URL is a credential.** Anyone who has it can post to your channel. It is read from a hidden prompt, from stdin or from an environment variable (`--from-env`), never from an argument. It is stored as the encrypted secret `webhook/NAME`, which `secret list`, `secret set` and `secret remove` do not touch, and it is never shown again, written to agentctl.yaml, a log, an error, the audit log or the screen. An agent never gets it, and none of the alert commands is on the assistant's allowlist. The webhook names and kinds and the default rules are in the encrypted state; a use of alerts raises the state format to 6 (a build that does not know it refuses to read the file instead of dropping the alerts). An agent's own rules are in its managed spec, with webhook names only.

Delivery rules:

- https only. Plain http is allowed only for a loopback address together with `--allow-private`, for local tests.
- No redirects, no proxy, a 10 second timeout, 3 tries (a `Retry-After` of up to 60 s is honoured; a 4xx other than 429 is not retried).
- Private, loopback, link-local, metadata, CGNAT and mapped addresses are refused **when connecting**, so a name that resolves to one (or changes after the check) cannot be used. A webhook that must reach an internal server needs `--allow-private`, per webhook.
- At most once. The id of the last run handled is saved before sending, so a restart or a crash cannot send the same alert twice. A message that failed all 3 tries is not retried later; the failure shows in `agent alerts`, in the TUI and on the agent page, without the URL.

## What is sent

Only the agent name, the level, the time and the summary of the run, with markup and mentions escaped (`@everyone`, `<!channel>`, links), control characters removed and cut to 500 characters. Never the transcript, a tool result or a path. Slack gets `mrkdwn` off and `link_names` off; Discord gets `allowed_mentions` empty.

## Who sends

A host process, never the agent. The per-agent process that keeps cloud access fresh ([#46](plans/0046-credential-renewal.md)) also watches the run records, so alerts work with the TUI and `agentctl serve` closed. It exists while the agent runs. Chat messages go through `agentctl serve` when it is up, are appended to the chat directly when it is down, and are queued until the next pass when that is not possible either. A message in chat starts with `[alert]`.

## Limits

- **The agent judges its own level.** A model can be wrong, or calm about something serious. Alerts tell you what the agent said, not what is true.
- **Run records are hostile input.** The agent can write anything in its folder. It cannot choose the destination, send more than the rate limit, break out of the message, or make a time in the future count, but it can lie about its own level, so a compromised agent can silence its own alerts. A failed run, a run that does not end and a missing level are still alerts or warnings.
- **A run that ends just as the agent stops** is handled when the agent next starts (the position is saved). A host process that has just started and has no memory ignores runs older than 10 minutes, so an old history is not announced again.
- The mark counts runs that went to chat since you last looked. Opening the Runs screen, `m` in the agents list or `agent alerts --ack` clears it.
- No desktop notifications and no email. The AI panel cannot change alerts yet.
