# agentctl launch

Create, give permissions to and start a managed agent in one step

Creates an agent that agentctl itself runs and supervises (a Claude Code or
Codex session, or a BYOK agent), binds each --role (with the same plan and
confirmation as 'agentctl bind'; --yes skips it) and starts it. Talk to it with
'agentctl chat NAME'; that needs 'agentctl serve' running. See docs/managed-agents.md.

```
agentctl launch NAME --kind claude-code|codex|byok [flags]
```

## Examples

```
  agentctl launch reviewer --kind claude-code --role s3-reader --access read --workdir ~/code/app
  agentctl launch coder --kind codex --task "fix the failing tests" --yes
  agentctl launch helper --kind byok --provider openai --model gpt-4.1
  agentctl launch helper --kind byok --provider openai --model gpt-4.1 --runtime docker   # in a container (needs control.listen)
  agentctl launch coder --kind codex --runtime docker --image my-codex:latest
  agentctl image build codex && agentctl launch coder --kind codex --runtime docker --preset aws-read-all   # AWS read-only in a container
```

## Flags

```
      --access string                           the agent's own tool access: read, edit (default) or full
      --agentctl-binary string                  Linux agentctl binary to run in the container (default: this binary on Linux, else the matching release; config runtime.agentctl_binary)
      --allow agentctl module commands MODULE   a module command set the agent may run, MODULE:SET (repeatable; see agentctl module commands MODULE); read and edit access only
      --arg stringArray                         extra argument for the claude/codex command line (repeatable)
      --at string                               repeat the task at this local time, HH:MM; needs --task
      --base-url string                         API address for byok agents (compatible endpoints; https, or http to localhost)
      --container-user string                   UID[:GID] the container runs as (docker; default: you, or a non-root user if you are root)
      --days string                             with --at: weekdays, e.g. mon,tue or weekdays (default every day)
      --every string                            repeat the task at this interval, 1m to 7d (5m, 1h, 1d); needs --task
      --image agentctl image build              container image for --runtime docker (byok: default is runtime.docker_image; claude-code and codex: agentctl/<kind>:local, see agentctl image build)
      --kind string                             claude-code, codex or byok (required)
      --model string                            model name (optional for claude-code, codex and byok anthropic; required for byok openai and openrouter)
      --no-start                                create the agent and bind its roles but do not start it
      --preset agentctl role presets            permission preset to create (or reuse) and bind, e.g. aws-read-all (repeatable; list with agentctl role presets)
      --preset-param stringArray                parameter for a preset, key=value: repositories=api,web (github) or namespace=default (kubernetes)
      --provider string                         LLM provider for byok agents: anthropic, openai, openrouter
      --role stringArray                        role to bind (repeatable)
      --runtime string                          local, or docker (the agent runs in a container; needs control.listen, see docs/managed-agents.md) (default "local")
      --session string                          scheduled runs: fresh (default, a new session each time) or same (continue the chat session)
      --task string                             first instruction, run once when the agent first starts
      --workdir string                          folder the agent works in (default: a private folder in the agent's state)
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
