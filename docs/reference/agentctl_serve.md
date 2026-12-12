# agentctl serve

Run the control server that agents clock in to

Listens on a Unix socket in the workspace's .agentctl folder (control.sock,
mode 0600), records the heartbeats that agents send with 'agentctl heartbeat' and
carries chat messages between you and your agents ('agentctl chat').
Only one server runs per workspace. Stop it with Ctrl-C or SIGTERM.

```
agentctl serve
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl`](agentctl.md)
