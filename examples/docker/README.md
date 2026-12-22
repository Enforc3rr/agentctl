# Images for managed agents in Docker

`agentctl launch ... --runtime docker` runs the supervisor (`agentctl agent-run`) inside a container. agentctl mounts its own Linux binary into the container, so an image needs only what the agent itself uses.

| Kind | Image |
|---|---|
| `byok` | anything with `sh`; the default is `runtime.docker_image` (alpine) |
| `claude-code` | [claude-code/Dockerfile](claude-code/Dockerfile): a slim Debian with the Claude Code program, and nothing else |
| `codex` | [codex/Dockerfile](codex/Dockerfile): a slim Debian with the Codex program, and nothing else |
| `claude-code` + gcloud | [claude-code-gcloud/Dockerfile](claude-code-gcloud/Dockerfile): the same, plus the Google Cloud command line, for agents that use GCP |

agentctl writes these Dockerfiles itself, from the agent kind and the tools the agent's access needs (for example `gcloud` for GCP). You do not have to build anything: when you create an agent that runs in Docker, agentctl builds the image the first time and says so while it does ("Setting up the agent image: installing gcloud, 4 of 9"). Later agents with the same tools reuse it. The image is tagged `agentctl/<kind>:<12 characters of the Dockerfile's hash>`, so a changed Dockerfile is a new image and nothing is replaced under you. The old `agentctl/<kind>:local` images are not used any more: an agent that used one is moved to the new image the next time it starts.

There is no Node and no curl in the final image: the program is the native binary from the vendor's npm package, checked against a pinned hash, and the base image is pinned by digest. To build one by hand, for example to see what it does:

```sh
agentctl image build claude-code --tool gcloud    # same as what agentctl does by itself
```

A test keeps the copies here identical to what agentctl generates. They are not published images and CI does not build them. If you want an image of your own, build it and pass it with `--image`; agentctl never replaces or rebuilds an image you named:

```sh
docker build -t my-claude examples/docker/claude-code
agentctl config set control.listen :7443          # the container reaches `agentctl serve` over TLS
agentctl claude token set                         # or: agentctl provider set anthropic
agentctl launch reviewer --kind claude-code --runtime docker --image my-claude --workdir ~/code/app
agentctl serve &
agentctl chat reviewer -m "summarise the repo" --wait
```

Details, the mounts and the access levels: [docs/managed-agents.md](../../docs/managed-agents.md#running-in-docker). The package names and flags of the two CLIs change; check them against each project's own install instructions before relying on an image.
