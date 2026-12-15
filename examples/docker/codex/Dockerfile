# Image for `agentctl launch NAME --kind codex --runtime docker`.
# `agentctl image build codex` builds it as agentctl/codex:local; you can also
# build it by hand: docker build -t my-codex examples/docker/codex
# agentctl mounts its own binary and starts it as the container's command, so
# this image only needs the codex CLI and a non-root user.
# The base image is pinned by digest (node:22-slim) and the CLI by version.
# To update, change both here and in examples/docker/codex/Dockerfile.
FROM node:22-slim@sha256:bb1bfa8eeb0ecbb463fc52f1b689d147b73f53cc57ab6cf0d22eb27504e27070
RUN apt-get update \
    && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && npm install -g @openai/codex@0.177.4
# The node image ships a "node" user (uid 1000). On Linux agentctl runs the
# container as your own uid anyway; this is the default for Docker Desktop.
USER node
WORKDIR /home/node
