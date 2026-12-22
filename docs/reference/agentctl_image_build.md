# agentctl image build

Build the Docker image for claude-code or codex agents now

agentctl builds the image an agent needs by itself the first time the agent
starts, so you rarely need this. It builds a small image (a pinned Debian base,
git, the agent's CLI as a native binary, and the tools named with --tool) as
`agentctl/<kind>:<hash>`, running as a non-root user. Images are built on your
machine and never published. Needs the docker daemon and network.

```
agentctl image build claude-code|codex [flags]
```

## Examples

```
  agentctl image build codex
  agentctl image build claude-code --tool gcloud
```

## Flags

```
      --tool strings   a program to include, by id (gcloud); repeat for more
```

## Global flags

```
      --connection stringArray   use connection NAME of MODULE for this command, instead of the default (MODULE=NAME, repeatable)
      --json                     print machine-readable JSON
  -y, --yes                      answer yes to confirmations (for scripts); for assist it also agrees to send the assistant's context
```

See also: [`agentctl image`](agentctl_image.md)
