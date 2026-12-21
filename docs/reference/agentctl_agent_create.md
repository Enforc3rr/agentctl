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
  agentctl agent create builder --runtime remote  # runs on another machine: then agent enroll (see docs/remote-agents.md)
  agentctl agent create coder --kind codex --access edit --task "fix the tests"   # managed: agentctl runs it (see launch)
  agentctl agent create summarizer -- python3 -c "print('a, b')"   # command after -- keeps commas and quotes
```

## Flags

```
      --access string                           the agent's own tool access: read, edit (default) or full
      --allow agentctl module commands MODULE   a module command set the agent may run, MODULE:SET (repeatable; see agentctl module commands MODULE); read and edit access only
      --arg stringArray                         extra argument for the claude/codex command line (repeatable)
      --at string                               repeat the task at this local time, HH:MM; needs --task
      --base-url string                         API address for byok agents (compatible endpoints; https, or http to localhost)
      --cmd strings                             command and args, comma-separated
      --days string                             with --at: weekdays, e.g. mon,tue or weekdays (default every day)
      --description string                      what the agent does
      --env stringArray                         extra environment KEY=VALUE (repeatable; not secret)
      --every string                            repeat the task at this interval, 1m to 7d (5m, 1h, 1d); needs --task
      --image string                            container image for the docker runtime
      --kind string                             agent kind: claude-code, codex, byok, custom, process, or any label (codex and byok, or any of --provider/--model/--task/--access/--arg, make a managed agent) (default "custom")
      --label stringArray                       label key=value (repeatable)
      --model string                            model name (optional for claude-code, codex and byok anthropic; required for byok openai and openrouter)
      --provider string                         LLM provider for byok agents: anthropic, openai, openrouter
      --runtime string                          sandbox: local, docker, none or remote (default from agentctl.yaml; remote needs control.listen)
      --session string                          scheduled runs: fresh (default, a new session each time) or same (continue the chat session)
      --task string                             first instruction, run once when the agent first starts
      --workdir string                          working directory
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl agent`](agentctl_agent.md)
