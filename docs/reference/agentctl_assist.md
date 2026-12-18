# agentctl assist

Ask Claude Code, Codex or a model of your own to deploy an agent or set agentctl up

Describe what you want. For a new agent ("deploy an agent with AWS access that
reads all the resources") the assistant asks you the few things it needs (each
module has its own questions), finds a matching role or offers to create one,
and shows a plan. Nothing is created until you confirm the plan (--yes skips
that confirm; without a terminal it prints the plan and stops). Any other
request ("give bot the s3 role", "set up AWS") is handed to an assistant that
proposes agentctl commands (a second request, with the workspace view and the
command reference).

That assistant can only propose: every command is
checked against a fixed allowlist in agentctl, then shown to you, and runs only
if you approve it (a, approve; s, skip; e, edit; q, stop). Destructive or
granting steps ask a second time. Nothing runs through a shell.

Secrets never go to the model and are never taken from it. What is sent is a
redacted view of the workspace (agentctl.yaml with secrets removed, agent and
role names, the doctor report, whether each provider key is set) and the
command reference; you see a summary and are asked before the first request
(--show-context prints all of it). When a step needs an API key or token, you
type it at a hidden prompt.

Backends: --backend auto (default) uses the claude CLI, then the codex CLI,
then a stored provider key (anthropic, openai, openrouter); name one to force it.
Codex is never chosen automatically: --backend codex shows a warning (its sandbox can read your files) and needs a yes every session, or --allow-file-access without a terminal.
Without a terminal the assistant only prints its proposals (needs --yes to send)
and runs nothing. At most 20 steps per session.

```
agentctl assist [PROMPT...] [flags]
```

## Examples

```
  agentctl assist "set up AWS for my deploy bot with S3 read access"
  agentctl assist --backend anthropic --show-context "create a read-only GitHub role"
  agentctl assist --yes "what is missing in my setup?" < /dev/null   # proposals only
```

## Flags

```
      --accept-warnings     also create a plan that has warnings (wildcards, data reads, Resource *); --yes alone never accepts them
      --allow-file-access   without a terminal: accept that --backend codex can read your files (with a terminal you are asked every time)
      --backend string      auto, claude, codex, anthropic, openai or openrouter (default "auto")
      --model string        model name (anthropic defaults to claude-opus-5-5; openai and openrouter need one)
      --show-context        print everything that is sent before sending it
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl`](agentctl.md)
