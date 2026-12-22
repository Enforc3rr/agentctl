# agentctl alert webhook add

Add a webhook (the URL is read from a hidden prompt or stdin, never from arguments)

The URL is a credential: anyone who has it can post to your channel. It is read
from a hidden prompt, or from stdin when stdin is not a terminal, or from an
environment variable (--from-env). It is stored in the encrypted state and is
never shown again, written to a log or put in an error, and an agent never
sees it. https only; a webhook that must reach a private address
(an internal chat server) needs --allow-private. Adding a name that exists
replaces its URL.

```
agentctl alert webhook add NAME --kind slack|discord|generic [flags]
```

## Examples

```
  agentctl alert webhook add slack-ops --kind slack          # hidden prompt
  printf %s "$URL" | agentctl alert webhook add ops --kind discord
  agentctl alert webhook add pager --kind generic --from-env PAGER_URL
```

## Flags

```
      --allow-private     let this webhook reach a private, loopback or link-local address
      --from-env string   read the URL from this environment variable
      --kind string       slack, discord or generic (a JSON POST)
      --url-stdin         read the URL from stdin (the default when stdin is not a terminal)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl alert webhook`](agentctl_alert_webhook.md)
