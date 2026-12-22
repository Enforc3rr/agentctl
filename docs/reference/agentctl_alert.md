# agentctl alert

Alerts for scheduled agents: webhooks and the workspace defaults

A scheduled agent ends each run with a level: ok, warning or alert (a run that
failed counts as alert, a run with no level as warning). These commands set
where each level goes: the agent's chat with a mark in the agents list, and
webhooks (Slack, Discord, any URL). Defaults are set here; each agent can
change its own with "agentctl agent alerts NAME". See docs/alerts.md.

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

## Subcommands

- [`agentctl alert defaults`](agentctl_alert_defaults.md) Show or change where each level goes, for agents that set nothing of their own
- [`agentctl alert webhook`](agentctl_alert_webhook.md) Webhooks that receive alerts (the URL is stored encrypted and never shown again)

See also: [`agentctl`](agentctl.md)
