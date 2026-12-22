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
| an agent that is down and not coming back by itself ([keep running](managed-agents.md#keep-running)) | `alert` once, and once more when it is back |
| credential renewal failing ([#46](plans/0046-credential-renewal.md)) | `alert` once, and once more when it is back |

A route is "chat" (which includes the mark) and any number of webhooks. A level an agent does not set follows the workspace defaults; the defaults follow the built-in table above.

## No message every few minutes

An agent that runs every 5 minutes must not send 288 messages a day. What agentctl remembers is what it **delivered**. A message goes out when the level changes (to a warning or alert), again as a reminder while it lasts (every 6 hours by default; 10 minutes to 30 days, or `0`/`off`), and once on recovery. The recovery message goes to the route of the level it recovers from: if that level had no webhook, the webhook never hears that an alert it never saw is over.

At most 10 messages an hour per agent. A step into `alert` may use 3 more, so a noisy hour cannot hide a real outage. What the limit holds back is not lost and not replayed: it stays pending, and as soon as the hour has room the **current** state goes out as one message that says how late it is. The "muted" notice (sent once per hour) says which state is held back and from when sending resumes. Flapping that settles back to what was already delivered sends nothing.

## Agents that stop running

A scheduled agent that is started but has no completed run for longer than `max(3 intervals, 30 minutes)` (or has missed an `--at` time by more than an hour) raises one `alert`: "no completed run since ...". It follows the usual reminder and recovery rules. It counts from the start of the agent, from the last time the machine woke up, from a resume after a pause and from a change of the schedule, never from before. A skipped run is not a completed run. A run that is still going on is a sign of life until it has gone on for longer than a turn may take (1 hour, plus 15 minutes); then the alert says so, and a newer run does not make a stuck one look alive. An agent with `--at` and weekdays is not reported over a weekend. A paused schedule is not watched. A run that was interrupted counts as failed.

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
- A message the webhook does not take is kept in a queue (the message, never the URL) and retried with a growing wait for 24 hours. Only the newest state per agent and webhook is kept, so a webhook that was down is not sent hours of stale messages, and a late one says how late it is. After 24 hours it is given up and the status says so. Because a retry follows a failure, a message can arrive twice when the webhook took it but its answer was lost. The failure shows in `agent alerts`, in the agents list (`! webhook`), on the agent page and in Settings, without the URL.
- A webhook that is **removed** loses its queue, its status and its marks everywhere (shown at once, and the host forgets it within seconds). A webhook that is **replaced** (same name, new URL) loses its failing status, and the newest state that was queued for it is sent to the new URL at the next pass.
- A run is looked at once: its id is saved in a set before anything is sent, so a restart or a crash does not announce it again.

## What is sent

Only the agent name, the level, the time and the summary of the run, with markup and mentions escaped (`@everyone`, `<!channel>`, links), control characters removed and cut to 500 characters. Never the transcript, a tool result or a path. Slack gets `mrkdwn` off and `link_names` off; Discord gets `allowed_mentions` empty.

## Who sends

A host process, never the agent. The per-agent process that keeps cloud access fresh ([#46](plans/0046-credential-renewal.md)) also watches the run records, so alerts work with the TUI and `agentctl serve` closed. It exists while the agent runs, and while it is down and being restarted. Chat messages go through `agentctl serve` when it is up, are appended to the chat directly when it is down, and are queued until the next pass when that is not possible either. A message in chat starts with `[alert]`.

## Limits

- **The agent judges its own level.** A model can be wrong, or calm about something serious. Alerts tell you what the agent said, not what is true.
- **Run records are hostile input.** The agent can write anything in its folder. It cannot choose the destination, send more than the rate limit or break out of the message. A run is new because its record exists and its id is not in the handled set, whatever its id or time says, so a wrong clock or forged ids cannot hide later runs, and every unhandled run is looked at, oldest first, 25 per pass. It can still lie about its own level, so a compromised agent can silence its own alerts; the watchdog and the failed and interrupted rules limit that.
- **A run that ends just as the agent stops** is handled when the agent next starts (the position is saved). Run records dated more than 10 minutes ahead of the host's clock (a clock that was wrong, or altered records) never move the host's position: a few are looked at like any run; more than 64 are not looked at one by one and raise a single alert, "run records dated in the future: the clock changed or the records were altered". If the clock is put back, the position follows it, so the real runs after the correction are still looked at (and records of the wrong-clock period may be looked at once more). If the host's own file is damaged, it is restored from the copy made before the last save; if that is gone too, the latest finished run is announced once more. A host process with no memory of an agent (first use, or after an upgrade) takes the runs that exist as handled, except the latest finished one, which is evaluated.
- The mark counts every warning, alert, failed and unknown run since you last looked, whatever the route (a route only decides who is messaged). Opening the Runs screen, `m` in the agents list or `agent alerts --ack` clears it. The count is kept by the host pass (not a window over the newest runs), so an alert stays marked after a weekend away; before the host has run for an agent, the list falls back to its newest 200 runs. The list reads each agent's run folder through a cache that is never trusted for longer than 30 seconds or right after a change, so a refresh of unchanged runs reads no file; the host pass always lists fresh.
- No desktop notifications and no email. The AI panel cannot change alerts yet.
