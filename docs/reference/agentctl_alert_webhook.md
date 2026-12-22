# agentctl alert webhook

Webhooks that receive alerts (the URL is stored encrypted and never shown again)

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl alert webhook add`](agentctl_alert_webhook_add.md) Add a webhook (the URL is read from a hidden prompt or stdin, never from arguments)
- [`agentctl alert webhook list`](agentctl_alert_webhook_list.md) List webhooks, who uses them and how the last delivery went (never the URL)
- [`agentctl alert webhook remove`](agentctl_alert_webhook_remove.md) Remove a webhook and its URL (asks first when agents use it)
- [`agentctl alert webhook test`](agentctl_alert_webhook_test.md) Send "agentctl test alert" to a webhook

See also: [`agentctl alert`](agentctl_alert.md)
