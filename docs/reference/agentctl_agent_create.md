# agentctl agent create

Register a new agent

```
agentctl agent create NAME [-- COMMAND [ARGS...]] [flags]
```

## Examples

```
  agentctl agent create reviewer --kind claude-code --runtime docker --image node:22 --cmd "npx,@anthropic-ai/claude-code"
  agentctl agent create indexer --runtime local --cmd "python3,indexer.py"
  agentctl agent create ci-bot --runtime none     # runs elsewhere, only fetches credentials
  agentctl agent create summarizer -- python3 -c "print('a, b')"   # command after -- keeps commas and quotes
```

## Flags

```
      --cmd strings          command and args, comma-separated
      --description string   what the agent does
      --env stringArray      extra environment KEY=VALUE (repeatable; not secret)
      --image string         container image for the docker runtime
      --kind string          agent kind: claude-code, custom, process, or any label (default "custom")
      --label stringArray    label key=value (repeatable)
      --runtime string       sandbox: local, docker or none (default from agentctl.yaml)
      --workdir string       working directory
```

## Global flags

```
      --json   print machine-readable JSON
  -y, --yes    answer yes to confirmations (for scripts)
```

See also: [`agentctl agent`](agentctl_agent.md)
