# agentctl agent keep-running

Show or set whether an agent is restarted after a crash or a reboot

Managed local and Docker agents are restarted by default: after a crash by the
agent's own host process, and after a reboot by the boot service (see
"agentctl keep-running install"). "agent stop" turns the wish off until the next
start. This switch turns restarts off for one agent for good. With no on or off
it shows the state.

```
agentctl agent keep-running NAME [on|off]
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
