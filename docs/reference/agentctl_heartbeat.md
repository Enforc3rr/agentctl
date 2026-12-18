# agentctl heartbeat

Clock in from inside an agent (needs agentctl serve running)

Sends a heartbeat to 'agentctl serve'. Run it from an agent started by agentctl:
it reads AGENTCTL_CONTROL_URL (a unix:// socket, or tls://host:port with the CA pinned by
AGENTCTL_CONTROL_CA or AGENTCTL_CONTROL_CA_SHA256) and the agent's token (the file in AGENTCTL_AGENT_TOKEN_FILE, or the control-token file in
AGENTCTL_CREDENTIALS_DIR, else AGENTCTL_AGENT_TOKEN). With --every it keeps
sending until killed. It never needs the workspace or the state.

```
agentctl heartbeat [flags]
```

## Examples

```
  agentctl heartbeat --state working --task "indexing repo"
  agentctl heartbeat --every 30s --task "waiting for jobs" --state idle
```

## Flags

```
      --every duration   keep sending at this interval until killed
      --state string     idle, working or blocked (default "working")
      --task string      what the agent is doing (shortened to 200 characters)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
