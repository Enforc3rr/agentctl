# Images for managed agents in Docker

`agentctl launch ... --runtime docker` runs the supervisor (`agentctl agent-run`) inside a container. agentctl mounts its own Linux binary into the container, so an image needs only what the agent itself uses.

| Kind | Image |
|---|---|
| `byok` | anything with `sh`; the default is `runtime.docker_image` (alpine) |
| `claude-code` | [claude-code/Dockerfile](claude-code/Dockerfile): node slim plus `npm i -g @anthropic-ai/claude-code`, non-root user |
| `codex` | [codex/Dockerfile](codex/Dockerfile): node slim plus `npm i -g @openai/codex`, non-root user |

These are examples, not published images. CI does not build them. Build and use one:

```sh
docker build -t my-claude examples/docker/claude-code
agentctl config set control.listen :7443          # the container reaches `agentctl serve` over TLS
agentctl provider set anthropic                   # your own ~/.claude login is NOT mounted
agentctl launch reviewer --kind claude-code --runtime docker --image my-claude --workdir ~/code/app
agentctl serve &
agentctl chat reviewer -m "summarise the repo" --wait
```

Details, the mounts and the access levels: [docs/managed-agents.md](../../docs/managed-agents.md#running-in-docker). The package names and flags of the two CLIs change; check them against each project's own install instructions before relying on an image.
