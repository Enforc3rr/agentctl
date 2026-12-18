# agentctl image build

Build the local Docker image for claude-code or codex agents

Builds the embedded Dockerfile (a pinned node base image plus the agent's CLI,
running as a non-root user) as `agentctl/<kind>:local`. 'agentctl launch --runtime docker'
uses that tag by default for these kinds. Needs the docker daemon and network.

```
agentctl image build claude-code|codex
```

## Examples

```
  agentctl image build codex
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl image`](agentctl_image.md)
