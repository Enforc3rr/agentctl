# Image for `agentctl launch NAME --kind claude-code --runtime docker --image IMAGE`.
# agentctl mounts its own binary and starts it as the container's command, so
# this image only needs the claude CLI and a non-root user.
FROM node:22-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends git ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && npm install -g @anthropic-ai/claude-code
# The node image ships a "node" user (uid 1000). On Linux agentctl runs the
# container as your own uid anyway; this is the default for Docker Desktop.
USER node
WORKDIR /home/node
