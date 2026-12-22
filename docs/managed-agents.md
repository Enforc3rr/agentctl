# Managed agents

Instead of registering a program you run yourself, you can have agentctl launch an agent and supervise it as a subprocess: a Claude Code session, a Codex session, or (planned) a built-in agent that calls an LLM API with your own key. You give it permissions with roles like any other agent, and you talk to it with [chat](chat.md).

```sh
agentctl serve &                                   # chat and clock-in need the control server
agentctl provider set anthropic                    # optional: Claude Code can use its own login instead
agentctl launch reviewer --kind claude-code --role s3-reader --access read --workdir ~/code/app
agentctl chat reviewer -m "summarise the open TODOs" --wait 120s
agentctl agent stop reviewer
```

`launch` is create, `bind` for every `--role` (same plan and confirmation as `agentctl bind`; the global `--yes` skips it) and `agent start`, in one step. Everything that can be checked is checked before the agent is created (roles exist, the CLI is installed, the key is stored). If a later step fails, the agent is not deleted: the error says what was done and what to run next.

## Kinds

| Kind | What runs | Driver |
|---|---|---|
| `claude-code` | the `claude` CLI, one `claude -p` per message | built |
| `codex` | the `codex` CLI, one `codex exec` per message | built (flags not verified, see below) |
| `byok` | a built-in agent loop that calls `--provider` (`anthropic`, `openai`, `openrouter`) directly with your stored key | built, see [BYOK agents](#byok-agents) |

Managed agents run with the local runtime (the default) or in Docker ([below](#running-in-docker)); `none` is refused. They take no `--cmd`. An agent is managed when it has a managed spec: `launch`, or `agent create` with `--kind codex|byok` or any of `--provider --model --task --access --arg`. A plain `agent create x --kind claude-code|codex|byok -- cmd ...` (a command and none of the managed flags) stays an ordinary agent that runs your own command.

Flags (on `launch` and `agent create`): `--model`, `--provider` and `--base-url` (byok), `--task TEXT` (a first instruction, handled once the first time the agent starts, like a first chat message), `--access read|edit|full` (default `edit`), `--arg ARG` (repeatable, appended to the claude/codex command line), `--workdir DIR` (default: a private `work` folder in the agent's state).

## Access levels

Access is what the agent's own tools may do on this machine. It is separate from the cloud permissions that come from its bound roles.

| Access | claude-code | codex |
|---|---|---|
| `read` | `--restricted --tools=Read,Grep,Glob --permission-mode dontAsk --allowedTools=Read(//WORKDIR/**),Grep,Glob` | `--sandbox read-only` |
| `edit` | `--restricted --permission-mode acceptEdits` | `--sandbox workspace-write --ask-for-approval never` |
| `full` | `--dangerously-skip-permissions` | `--dangerously-bypass-approvals-and-sandbox` |

Every claude call also gets `--setting-sources user`, so a `.claude/settings.json` in the working folder (project or local settings) cannot widen the agent's access; your user settings and your login still apply (the login is not a setting). From `claude --help` (2.1.x): `--tools` picks the built-in tools, `dontAsk` is the mode that never prompts and denies what is not allowed, and `--restricted` removes Bash and WebFetch, ignores settings files and confines the file tools to the working folder. The Read rule scopes reading to the working folder with claude's absolute path syntax (`//` prefix); this was checked only as command line shape, not against the API.

`--arg` values come last, so they can change or override all of this; `launch` and `agent create` warn when one looks like it does. The **Codex flags** (`exec`, `--skip-git-repo-check`, `--json`, `--output-last-message`, `--sandbox`, `--ask-for-approval`, `exec resume ID`) follow the Codex docs from memory and **were not verified against a real install**; they are all in `codexArgs` in `internal/agentrun/codex.go`, and the tests use a fake `codex`. Codex resumes only by the thread id it printed, never `resume --last`; without an id a turn starts a new session.

In print mode neither CLI can ask you to approve a tool, so with `read` and `edit` a shell command is simply not available (`edit` runs claude with `--restricted`).

### What access does not protect

Process isolation is not a security boundary. Everything runs as your OS user:

- In `read` and `edit`, claude's file tools are confined to the working folder, and the default folder (`<agent folder>/work`) holds no credentials or tokens; a `--workdir` that contains, lies inside or (through symlinks) resolves into the workspace's `.agentctl` folder is refused. This relies on claude honouring its own restrictions.
- In `full` (and in codex `full`), the agent can read any file your user can read: your age identity, `.agentctl/operator-token`, other agents' credentials and tokens, `~/.ssh`. With the operator token it can answer as the operator. Treat `full` as handing it your account.
- The supervisor strips `AGENTCTL_*` from the child's environment, which only keeps the chat token out of accidental reach; it does not stop a tool that can read files.

Docker is the fix: see [Running in Docker](#running-in-docker). There the agent runs as the container's user and sees only its mounts.

## How it runs

`agent start` starts a hidden supervisor, `agentctl agent-run AGENT_ID`, detached like any local agent, with its output in the agent's `agent.log` (`agentctl agent logs NAME`). The binary path is looked up at every start and never stored. The supervisor:

- clocks in with heartbeats (`working` while a turn runs, `idle` while it waits);
- runs the first `--task` once, then waits for chat messages (long poll like `agentctl inbox --wait 25s`); messages that arrive together become one prompt;
- runs one turn through the driver and sends the reply. Replies are cut at 15000 bytes with a note. If a turn fails, the operator sees "(turn failed; see agent.log)" and the details go only to the log. A failed turn is never retried (it may have had side effects). Delivery is at most once, as for `examples/chat/claude-code/run.sh`: a message being worked on when the agent is killed is not offered again;
- keeps the CLI's session id in the agent's folder, so the first message starts a session and later ones resume it, also after a restart;
- when `agentctl serve` is not running, retries with a growing delay and logs that once. Start `serve` and the agent picks up;
- if claude/codex no longer knows the stored session, clears it and retries that turn once as a new session (logged);
- never drops a reply because `serve` was down: undelivered replies are kept in `reply-spool.jsonl` (0600) in the agent's folder and sent in order, before any new message is taken;
- exits on SIGTERM or Ctrl-C. The child runs in its own process group (a process tree on Windows); on SIGTERM the supervisor kills that whole group and waits for it, so the CLI and the tools it started die with the agent on every OS, not only where `agent stop` can signal a group. On Windows `agent stop` also kills the supervisor's tree with `taskkill /T /F`. If the supervisor is SIGKILLed (the last resort of `stop`), the child group is orphaned.

The CLI child gets the supervisor's environment without any `AGENTCTL_*` variable.

`agentctl agent start` fails at once, before anything is launched, if the CLI is not on PATH, a byok key is missing, or a byok agent for openai or openrouter has no `--model`.

## Streaming replies

The supervisor streams a driver's reply to the chat while it is written, so `agentctl chat` and the TUI show it growing (see [chat](chat.md#streaming-a-reply-in-progress)). The reply that is stored in the history is still the final message only. Deltas are sent at most about four a second (a delta every 250 ms, with whatever text arrived in between); streaming is best effort and never delays or changes the final message, and if `serve` is down the reply is spooled as before.

| Kind | Streams | How |
|---|---|---|
| `claude-code` | yes | `claude -p --output-format stream-json --verbose --include-partial-messages`: the `text_delta` events of the main conversation are streamed (a sub-agent's text and the model's thinking are not); the `result` line gives the final reply and the session id, so resume works as before. The lost-session check reads only claude's own words (stderr, `system` lines and error `result` lines), never the model's text or tool output, so a file that happens to say "session not found" cannot make a turn run twice. Checked against `claude --help` of 2.1.x: `--output-format stream-json` needs `--verbose` with `--print`, and `--include-partial-messages` ("Include partial message chunks as they arrive") works only with `--print` and `stream-json`. When the model uses a tool and then writes again, the shown text starts over, because the reply is the last message. |
| `byok` | yes | The request sets `stream: true` and the answer is read as server-sent events. Anthropic: `content_block_delta` with `text_delta` (shown) and `input_json_delta` (tool-call arguments, put together), `message_delta` for the stop reason, `message_stop` to end, `error` events. OpenAI-compatible: `choices[0].delta.content` (shown) and `tool_calls` deltas put together by index (the id and name come first, then fragments of the arguments), `finish_reason`, and `data: [DONE]`. A server that ignores `stream` and answers with plain JSON works too. |
| `codex` | no | As far as the Codex docs go, `codex exec --json` reports each agent message once, complete (an `item.completed` event), not as incremental text, so there is nothing to stream. **Unverified**: codex is not installed on the machine this was built on. |

Only the model's text is streamed; tool calls are put together and run as before. In byok, the key is redacted in what is streamed as in the reply (also when the key is split across two pieces: a tail that could still become the key is held back until the next piece decides). The retry rule is stricter for streams: a failed request is repeated (429, 5xx, a stream cut off or with an overloaded/server error event, up to three times) only if no text of that request has reached the chat yet; after that the turn fails with the provider's message and is not retried, as for any non-retryable error. In particular an Anthropic `overloaded_error` (or any other `error` event) that arrives after text has streamed fails the turn: the operator sees `(turn failed; see agent.log)`. The step cap, refusal and content-filter handling and history persistence are unchanged; a refused or filtered reply replaces what was streamed.

## BYOK agents

`--kind byok` runs agentctl's own agent loop in the supervisor, with no CLI to install. It needs `--provider` and the matching key (`agentctl provider set PROVIDER`).

| Provider | API | Model |
|---|---|---|
| `anthropic` | Messages API, `https://api.anthropic.com/v1/messages` | default `claude-opus-5-5`, change with `--model` |
| `openai` | Chat Completions, `https://api.openai.com/v1/chat/completions` | `--model` is required: agentctl does not guess model names |
| `openrouter` | Chat Completions, `https://openrouter.ai/api/v1/chat/completions` (sends `X-Title: agentctl`) | `--model` is required |

`--base-url` replaces the API address (for compatible endpoints). It must be `https`, or `http` to localhost. Only the key, the model and the conversation go to that address.

**Tools by access level.** The agent can use only these:

| Access | Tools |
|---|---|
| `read` | `read_file` (optional line range), `list_dir`, `search` (regex over files) |
| `edit` | the read tools, `write_file`, `edit_file` (exact replace of a string that occurs once) |
| `full` | the edit tools and `run_command` (`sh -c`, `cmd /C` on Windows) |

**Protected paths.** `write_file` and `edit_file` refuse any path with a component named `.git`, `.envrc`, `.vscode`, `.idea`, `.claude`, `.codex`, `.agents` or `.mcp.json`, at any depth, compared case-insensitively and also after symlinks are resolved: files there can make git, direnv, editors or other agent tools run code. Reading them is allowed. `run_command` is not subject to this list. Files are written through a temporary file and a rename, so a hard link to the old file is not written through, and `read_file` and `edit_file` refuse anything that is not a regular file.

The file tools are confined to the working folder: paths are resolved with symlinks followed and anything outside (`..`, absolute paths, a symlink pointing out) is refused. Output is capped (30 KB). `run_command` runs in the working folder with a 120 s timeout (the model may ask for up to 600 s); on timeout or stop its whole process group is killed. Its environment is the agent's environment: **the cloud credentials of the bound roles are there, so with `full` the model can use the agent's cloud permissions through shell commands.** The provider key and all `AGENTCTL_*` variables are not. `run_command` is not confined to the working folder: a shell can read anything your user can (see "What access does not protect").

**The loop.** Each message is one turn: the model is called, its tool calls are run and the results sent back, until it answers, at most 40 model calls per turn (then the reply is what it has so far plus a note). Rate limits (429) and server errors (5xx) are retried up to three times, honouring `Retry-After` (at most 60 s); any other error from the provider fails the turn, with the provider's message and never the key. Each tool call is logged to `agent.log` by name and a short summary, never file contents.

**Errors and limits.** A reply the model refuses, or the provider's content filter blocks, is shown as `(the model refused: ...)` or `(blocked by the provider's content filter)`. A request redirected to another host is refused, so the key is never sent there. If the provider says the conversation is too long (context length), the oldest half of the earlier turns is dropped and the call is retried once; if that fails too, the turn fails: stop the agent and delete `history.json` in its folder to start a new conversation.

**The key is not protected from a `full` agent.** Redaction of the key in replies, history, logs and errors is an exact-string match and best effort (a model can print it split, encoded or reversed). More importantly, at `full` access `run_command` runs as the same OS user as the supervisor, so a command can read the key from the supervisor's environment (for example `/proc/PPID/environ`) or decrypt the workspace with your identity file. The `AGENTCTL_*` and key variables are removed from the command's own environment only. Use `read` or `edit` access if the model must not be able to reach the key.

**History.** The conversation is kept in `history.json` (0600) in the agent's folder, so a restart continues it. It contains what the tools returned (file contents, command output). When it passes about 200 KB the oldest whole turns are dropped; a tool call is never separated from its result. A turn that fails is not kept.

## Provider keys

```sh
agentctl provider set openai                       # hidden prompt on a terminal, else stdin
printf %s "$KEY" | agentctl provider set anthropic
agentctl claude token set                           # a Claude subscription token for Claude Code in Docker (from `claude setup-token`); wins over the API key there
agentctl claude token status                        # stored or not; never prints it
agentctl claude token remove
agentctl claude token use apikey                    # switch who pays: the choice is recorded when the first credential is stored and only changed by this (or `i` in the review)
agentctl provider set openrouter --from-env OPENROUTER_API_KEY
agentctl provider list                             # which are set, with the last 4 characters
agentctl provider remove openai
```

Keys are stored in the encrypted state (`state.age`) in `State.Secrets` as `provider/<name>`, so **everyone who can decrypt the workspace can read them**, and a leaked identity file leaks them. Setting and removing are in the audit log without the value. Modules and plugins cannot read `provider/*` secrets.

At start the key goes only into the supervisor's environment: `ANTHROPIC_API_KEY` for `claude-code` if an anthropic key is stored, `OPENAI_API_KEY` for `codex` if an openai key is stored, `AGENTCTL_LLM_API_KEY` for `byok` (read by the built-in loop, which removes it from the environment of the commands it runs). Without a stored key, `claude` and `codex` use the operator's own login (HOME is kept in the agent's environment; your shell's `ANTHROPIC_API_KEY` is not). Keys are never written to a file or the log and never put on a command line. `provider list` shows only set or not set and when; `secret set provider/NAME` is refused (use `provider set`).

**A key passed to claude or codex is visible to the tools the agent runs.** With `edit` or `full` (and codex), `env` or `curl` run by the agent can read it and could print it into a chat reply, which is stored in the chat log. Where you can, store no key and let the CLI use your own login.

`agentctl doctor` reports whether `claude` and `codex` are on PATH and which keys are set (never the values).

## Running in Docker

`agentctl launch NAME --kind byok --provider openai --model gpt-4.1 --runtime docker` (or `agent create ... --runtime docker`, then `agent start`) runs the supervisor, `agentctl agent-run`, inside a container. Only that process and what it starts run in the container; `agentctl serve` stays on the host.

**What you need first**

- The network listener: `agentctl config set control.listen :7443` and `agentctl serve` ([remote agents](remote-agents.md)). The supervisor in the container clocks in and chats over TLS through `host.docker.internal`. Without it `launch` and `agent start` stop with a hint before anything is created or issued.
- A stored provider key for the kind: `agentctl provider set openai` (byok) or `anthropic` (claude-code) or `openai` (codex). **Your own login (`~/.claude`, `~/.codex`) is not mounted, so claude-code and codex in Docker always use a stored key**; without one the start fails and says so.
- An image. byok defaults to `runtime.docker_image` (alpine; it only needs `sh` for `run_command`). For claude-code and codex agentctl writes a small Dockerfile itself (a slim Debian with the agent's program, plus the tools the agent's access needs, such as `gcloud` for GCP) and builds it the first time you create an agent that needs it; you do not run a command. The image is tagged `agentctl/<kind>:<hash of the Dockerfile>` and carries the labels `io.agentctl.built-by` and `io.agentctl.dockerfile-sha256`; agentctl uses an image only when both match, so one that someone else tagged is never trusted. The old `agentctl/<kind>:local` images (Node based) are not used: an agent that has one is moved to the new image when it starts, which says so once in the start output and the audit log (node and npm are not in the new image; `--image` keeps a custom one). `--image` uses any other image, and agentctl never builds over it. `agentctl image build KIND [--tool gcloud]` does the same build by hand. The build's full output is in `image-build.log` in the cache folder (press `l` in the TUI while it runs: the "setup log").

**A firewall can keep the container out.** The agent in the container reaches `agentctl serve` through `host.docker.internal`. A firewall on the host (ufw on Ubuntu, firewalld) often drops that traffic: the agent starts, but it never clocks in and its chat is dead. agentctl checks this with a throwaway container from the agent's image on the default bridge network, the one a real agent uses (curl, 5 seconds, the same `--add-host` flag, the workspace CA mounted read-only): a verified TLS handshake proves it is our serve. The check runs as a step of the AI panel's setup, in `agentctl doctor` (`container reach`), and in the background in the agent's host process after a start. `agent start` itself never waits for it: it prints one warning line from a result that is already kept, and the result of the background check (kept in `.agentctl/reach.json` of the workspace: 10 minutes, "blocked" only 1 minute, "could not tell" 2 minutes doubling after each repeat; a Docker agent clocking in clears "blocked" at once) is what `agent list`, `agent show` and the agent page read. Scheduled runs do not check. An agent on this machine can write that file, so it holds numbers only (the outcome, a cause code, the time, the listener address and port); every reader checks them and builds the words itself, and a start or a list never shows a command from it: it says to run `agentctl doctor`, which runs the check and prints the command.

There are three answers: reachable, blocked, and not known. A firewall is named only when the container ran, curl ended with a connect timeout or a refusal, this machine itself reaches our serve at the same address, and the listener is bound to an address the bridge can reach. Anything else gets its own plain sentence and no firewall command: a missing sandbox image (`agentctl image build`), a Docker error, an image without curl, a name or certificate error (`control.tls_hosts`), a listener on loopback or on an address that is not the bridge's, nothing answering on the address. Rootless Docker, Docker Desktop and Podman do not connect containers through `docker0`, so there the answer is one honest sentence and no command.

When it is the firewall, the panel says "This machine's firewall blocks containers from reaching agentctl, so the agent could not chat with you or report in", shows the exact command and the command that takes it back, names the interface and port it opens (only containers on this machine, not your network), and offers `enter` to run it in your terminal, `r` to check again and `c` to go on without chat (the agent runs and scheduled runs still work). agentctl never changes a firewall without that key press.

| Firewall | Allow | Take it back |
| --- | --- | --- |
| ufw | `sudo ufw allow in on docker0 to any port PORT proto tcp` | `sudo ufw delete allow in on docker0 to any port PORT proto tcp` |
| firewalld | `sudo sh -c "firewall-cmd --zone=docker --add-port=PORT/tcp --permanent && firewall-cmd --reload"` | `sudo sh -c "firewall-cmd --zone=docker --remove-port=PORT/tcp --permanent && firewall-cmd --reload"` |

The interface name comes from the default bridge network and is only used when it is letters, digits, `-`, `_` or `.` and at most 15 characters. The firewalld command needs the `docker` zone (firewalld 0.9 and newer with Docker). A running agent that has not clocked in since it started shows `no contact` in the list and on its page, with the reason.

**The agentctl binary in the container.** `agent start` picks it in this order and prints which one:

1. `--agentctl-binary PATH` (on `launch` and `agent start`) or `runtime.agentctl_binary`: a Linux ELF for the image's architecture, checked before use.
2. On a Linux host, the running `agentctl`, mounted read-only, when its architecture matches the image's **and it is a static build** (releases are; a plain `go build` with cgo is dynamic and would crash in alpine, so it is not used: build with `CGO_ENABLED=0`). A file that cannot be read as ELF counts as not static.
3. The release that matches the running version, downloaded from GitHub and cached in your user cache folder (`$AGENTCTL_CACHE_DIR`, or the OS cache folder; never a shared temp folder, and a cache folder that belongs to someone else or is group or world writable is refused). This is what a macOS or Windows host uses. The download only follows redirects to `github.com`, `objects.githubusercontent.com` and `release-assets.githubusercontent.com`, never from https to http. It is verified against the release's `checksums.txt`, **which comes from the same release, so it is not a signature**: it catches a corrupted or swapped archive, not a compromised release. The verified SHA-256 is stored next to the binary and checked again before every mount. If you need more, build the binary yourself and use 1.
4. A `dev` build that cannot use 2 or 3 fails and names `--agentctl-binary PATH` and `runtime.agentctl_binary`.

**What the container sees**

| Mount | Where | Mode |
|---|---|---|
| the agent's folder (`managed.json`, session and history files, the default `work` folder, a `home` folder) | `/agentctl/agents/ID` | read-write |
| the credentials folder (cloud credentials, control token and CA) | `/run/agentctl`, and over `/agentctl/agents/ID/credentials` | read-only |
| a private folder holding only the provider key file, created per start | `/run/agentctl-secret` | read-write |
| the agentctl binary | `/opt/agentctl/agentctl` | read-only |
| a custom `--workdir` | `/work` (the container's working directory) | read-write |

Nothing else: not the workspace, `.agentctl`, your identity file or your home folder. The working folder is resolved first (symlinks in it and in every parent), the resolved path is what is mounted, and a folder that resolves to, into or around `.agentctl` (which holds every agent's folder), a folder containing your identity file, or your home folder itself (or a folder containing it) is refused. `HOME` is `/agentctl/agents/ID/home`.

Hardening on every managed container: `--cap-drop ALL`, `--pids-limit 512`, `--security-opt no-new-privileges`, no restart policy, and `--read-only` with a tmpfs `/tmp` for byok. claude-code and codex do not get `--read-only` by default because the npm CLIs write outside the mounted folders; set `agentctl config set runtime.read_only_root true` (or `false` for byok) to change it for all managed agents. On Linux the container runs as your uid and gid. If you are root it never runs as root: it uses the owner of a custom working folder, or 65532 for the default one, and agentctl hands the agent folder to that user. agentctl never changes the owner of a `--workdir` you give it: if it belongs to another uid, the start is refused and tells you to `chown` it yourself, run as a non-root user, or pass `--container-user UID[:GID]` (or `runtime.container_user`). On macOS and Windows Docker Desktop maps ownership and the image's user is used. Paths with a colon cannot be mounted. Images that start with `-` are refused. `host.docker.internal` points at the host, so **a service on the host bound to 0.0.0.0 (not only agentctl's) is reachable from the container**; bind services to loopback or firewall them.

**The provider key** is never in the container environment (`docker inspect` shows that) or in the agent's folder. `agent start` writes it to `llm-key` (mode 0600) in a fresh per-start folder outside the agent folder, mounted at `/run/agentctl-secret` and holding nothing else. The supervisor reads it at startup and deletes the file at once, and on Linux marks itself non-dumpable (`prctl(PR_SET_DUMPABLE, 0)`), so tools running as the same uid cannot read its memory through `/proc/PID/mem`. This is best effort. Because the key is read once, the container has **no Docker restart policy**, on purpose: agentctl itself brings the agent back through the normal start, which issues the key again (see [Keep running](#keep-running)). A supervisor that starts without the key (a container Docker restarted on its own) exits and says so. `agent stop` removes the container, the credentials and the secret folder, even when `docker stop` fails (the stop error is still reported, and the agent stays marked running). A host reboot or crash can leave the secret folder until the next `agent start` or `agent stop`; `agentctl doctor` warns about it.

**The honest limit:** claude-code and codex need `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` in their own environment, so their tools (`env`, `curl`) can read the key; a byok agent's tools cannot (the key is not in their environment and the supervisor is non-dumpable), but the model can still be talked into misusing a key it holds in memory through its own tool calls. Use a key with a spending limit.

**Access levels in Docker.** The flags (`--access read|edit|full`) are the same, but `full` is contained: commands run as the container's user, and only the mounts above are visible. The agent cannot read your age identity, `.agentctl/operator-token`, other agents' tokens or `~/.ssh`. That closes the "same OS user" gap above. What it can still do with `full`: use its own cloud credentials and token, write to the working folder and its agent folder (but not rewrite its credentials, which are mounted read-only), and use the network. byok keeps its workdir confinement for the file tools on top of this.

**Lifecycle.** `agent stop` runs `docker stop -t 10` (the supervisor handles SIGTERM and stops its child) and then removes the container. `agent rotate-token` works as for any docker agent: the token file is in the mount and the supervisor re-reads it. `agent show` and the TUI detail show the runtime and image; `agentctl doctor` checks Docker, the listener and where the container's binary will come from.

```sh
agentctl config set control.listen :7443
agentctl provider set openai
agentctl launch helper --kind byok --provider openai --model gpt-4.1 --runtime docker --yes
agentctl serve &                       # if it is not running
agentctl chat helper -m "hello" --wait
agentctl launch coder --kind claude-code --runtime docker --image my-claude:latest --access full --workdir ~/code/app
```

## Codex in Docker with AWS read-only, from the TUI

Goal: a Codex running in a container whose AWS calls are read-only, in one form.

1. Set up AWS once: `S` (Settings), the AWS module (region, and the operator credentials agentctl uses to create IAM roles). Store an OpenAI key in Settings, Providers (a container cannot use your `~/.codex` login).
2. Press `n` (or `L`). Choose agent `Codex (CLI)` (`←` `→`); `Docker container` is already the default and the name `codex-1` is filled in. In **modules**, move to `AWS` and press `space`, then `ctrl+s` for step 2. Under AWS tick `AWS: read everything` (`preset: creates role aws-read-all`) and press `ctrl+s` again.
3. The wizard asks, only if they are missing:
   - to enable the network listener: it proposes `control.listen = <the address containers reach the host at>:7443` (read from what `--add-host host-gateway` gives a container, else the docker bridge gateway), not bound on other interfaces. **Any container on the default docker bridge can connect to it**, not only the agent's; the agent token and TLS are the protection (on Docker Desktop that address does not exist on the host, so it proposes `:7443` and says to firewall it), and offers to restart the built-in serve;
   - nothing about the image: it is built on its own when you press ctrl+s, with a progress bar (first time only);
   - a warning that `ReadOnlyAccess` can read your data (S3 objects, DynamoDB items, logs, and also Lambda environment variables, which are often secrets, SSM parameters, CloudFormation outputs and more), before anything is created. `AWS: view settings only` reads much less, but it is mostly metadata, not metadata only.
4. The launch creates the role `aws-read-all` (or reuses an identical one), shows the plan of the IAM changes and asks to apply them, creates the agent, binds the role and starts the container. Press `c` in its screen to chat.

Inside the container, `AWS_SHARED_CREDENTIALS_FILE` is `/run/agentctl/aws-credentials` (the container path, not the host one) and `AWS_PROFILE` is the role's name. The credentials folder is mounted read-only as a directory and the renewal process `agent start` leaves on the host (or `agentctl refresh`) replaces the files by atomic rename, so the new short-lived keys appear in the running container without a restart. The AWS CLI and SDKs in the image pick the file up with no configuration; the Codex image itself has no AWS CLI, so install one in your own image if the agent should call `aws`.

The same from the CLI:

```sh
agentctl role presets                                   # what is shipped
agentctl config set control.listen 172.17.0.1:7443      # the docker bridge address (docker network inspect bridge)
agentctl launch coder --kind codex --runtime docker --preset aws-read-all --workdir ~/code/app
```

Presets: `aws-read-all` (ReadOnlyAccess), `aws-view-only` (ViewOnlyAccess), `gcp-viewer` (roles/viewer), `github-read-contents` (`--preset-param repositories=api,web`), `k8s-view` (`--preset-param namespace=default`). Unknown `--preset-param` names are an error. A preset needs its module configured; if the role name is already taken by a role with a different spec, the launch stops rather than overwrite it. `--preset` may be repeated and combined with `--role`.

One thing to know about emulators: `modules.aws.endpoint` (LocalStack, moto) is passed to the agent as `AWS_ENDPOINT_URL` unchanged, so a container cannot reach an emulator that listens on the host's `127.0.0.1`. Real AWS is not affected.

## Schedules

A managed agent can repeat its task on a timetable. The task (`--task`) is what each run does.

```sh
agentctl launch vm-monitor --kind claude-code --access read --task "Check every VM in prateek-devbox: state, status checks, recent failed operations." --every 5m
agentctl agent schedule report --at 08:30 --days weekdays      # a local time, on some days
agentctl agent schedule vm-monitor                              # show it, with the next run
agentctl agent schedule vm-monitor --pause                      # also --resume, --off
agentctl agent run-now vm-monitor                               # one run now, even while paused
```

- `--every` takes 1 minute to 7 days (`5m`, `1h`, `1d`). `--at HH:MM` is local time, optionally with `--days mon,fri` or `weekdays`. A time that does not exist on a daylight saving change runs just after the gap; one that exists twice runs once.
- `--session fresh` (the default) starts a new conversation every run and never reads or writes the session used for chat. The prompt is the task, the previous run's result (cut to 2000 bytes and marked as data, not instructions) and a request to end with `LEVEL: ok`, `LEVEL: warning` or `LEVEL: alert`. `--session same` continues the chat session instead.
- A run that fails is recorded as `failed`. A reply with no level line is `unknown`, never `ok`.
- The supervisor runs the schedule, so it continues after the TUI closes and does not need `agentctl serve`. It runs once at start and then every interval. Turns never overlap: a tick that falls during a turn is recorded as `skipped` (once), and ticks missed while the agent was stopped or the machine slept are not replayed. The last start is kept in the agent's folder, so a restart does not cause an early or extra run.
- Pause, resume, schedule changes and run now reach a running agent (local or Docker) within about a second, through small files in the agent's folder (`schedule.json`, `run-now`) that the supervisor validates when it reads them. The encrypted state is the source of truth: a start discards those files. Changes are written to the audit log.
- A schedule replaces the one-time first task. The reply of a scheduled run is not posted to chat; it stays in the transcript.
- **Cost.** Every run uses tokens (or API credit) of the agent's provider. Every 5 minutes is 288 runs a day; the CLI warns for intervals under 15 minutes.
- **Run now and the next tick.** A manual run counts as a run: the next timer tick is one interval after it, not at the old time. A tick that was already queued when you paused the schedule or ran `--off` does not run (the schedule is checked again just before the run); run now still works while paused.
- **Sleep and clock changes.** The next run is worked out again from the wall clock at least every 30 seconds, so a suspended machine or a clock that was set forward or back is noticed. A daily run that is up to 10 minutes late still starts; later than that it is missed and waits for its next day. A last start in the future is not believed: it counts as now, so the next run is at most one interval away. Runs missed while asleep are not replayed.
- **Messages and stops.** The supervisor takes chat messages from `serve` only while no turn is running; during a turn they wait in `serve`. A batch already in flight when a turn starts is held in memory and handled next. If the agent is stopped while it holds a batch, the batch is not run: the supervisor tells you in chat "(N messages not handled: the agent was stopped; send them again)" (kept and sent later if `serve` is down). Nothing is written to disk for this, so a hard kill (power loss, `kill -9`) can still lose a held batch, as before. A message whose turn has started is handled at most once.
- A schedule needs the agent to be started (`agentctl agent start`). Stopped agents do not run.
- Schedules raise the state format to 4 for workspaces that use them (see [State format](#state-format)).

Who is told about a warning or an alert, and how often, is set with [alerts](alerts.md): chat and the agents list mark by default, webhooks on request.

## Transcripts

Every turn an agent takes (the first task, a chat message, a scheduled run) is recorded as it happens in the agent's folder, `.agentctl/agents/<id>/transcripts/` for a local workspace: `<run id>.jsonl` (one event per line: prompt, text, tool call, tool result, denied call, reply, error) and `<run id>.meta.json` (the index entry: kind, start, end, status, level, tokens when the CLI reports them, a one-line summary).

```sh
agentctl agent runs vm-monitor [--json] [--limit N]
agentctl agent transcript vm-monitor [RUN|last] [--json]
agentctl agent runs vm-monitor --delete RUN      # or --delete all; asks first
```

In the TUI press `t` on an agent: the Runs screen (enter opens a transcript; `p` pause, `r` run now, `d` delete runs), and in the transcript `[` and `]` for the previous and next run, `/` to search.

What you should know:

- **Transcripts hold command output.** What a tool printed (cloud listings, file contents) is in the file. They are plain files readable by your OS user (mode 0600 on Linux and macOS; Windows has no mode bits, so there the agent folder's ACL is what protects them), and kept until you delete them: nothing is pruned automatically. Deleting an agent deletes its transcripts (the confirmation says how many).
- **Redaction.** Before writing, the recorder removes the provider key, the control token, the values of credential-looking variables in the agent's environment (names with KEY, SECRET, TOKEN, PASSWORD, ...) and common formats: AWS access keys, GitHub tokens, Google `ya29.` tokens, Anthropic and OpenAI `sk-` keys, PEM private keys, long bearer tokens and credentials inside URLs (`scheme://user:password@host`, so `DATABASE_URL`-style values too). Strings inside JSON tool input are redacted after decoding, so a secret that JSON escapes is still found. It cannot remove a secret that has none of these forms, such as a password a command prints.
- **They are not tamper-proof, and the folder is treated as hostile.** An agent that can write its own folder (a `full` agent, or any agent with a shell in its work folder, or any Docker agent) can change or delete its transcripts, and can also change `schedule.json`, for example to a valid `every: 1m` that burns tokens until you notice. It can forge the previous result a fresh run is shown (that text is cut to 2000 bytes and marked as data, not instructions, but it is still text an agent wrote). The host side never trusts the folder: it refuses a linked `transcripts` folder, opens files without following links or blocking on a FIFO, checks the open file is a regular one, reads at most 8 MB of a transcript (a longer one ends with a "cut" note) and looks at a bounded number of entries; every read, write and delete goes through one helper (`internal/safefs`).
- **Disk use.** Every turn of a managed agent is recorded, scheduled or not, because the point is that another agent can read it later. Nothing is pruned: a run is a few KB, up to 64 KB per tool result, so an agent that runs every 5 minutes with chatty tools can write tens of MB a day. See the size with `du -sh .agentctl/agents/<id>/transcripts`, and delete with `agentctl agent runs NAME --delete RUN|all` (or in the TUI, `d` on the Runs screen).
- A tool result is cut at 64 KB with a note. A run that was killed leaves a readable partial transcript; after a restart it shows as `interrupted`. A failure to write a transcript is logged and never fails the turn.
- Printing escapes control characters, so a tool's output cannot move your cursor or set your terminal title. Run ids you give are validated, and links inside the transcripts folder are not followed.
- Claude Code transcripts come from its `stream-json` output (text, tool calls and results, permission denials, tokens as input plus output plus cache creation). Codex transcripts come from `codex exec --json` events; those event names were written from the docs and are **unverified** against a real install, so unknown events are tolerated and noted once. BYOK transcripts come from the built-in tool loop; they carry no token count.

## Module command sets

For an agent in Docker, a set can name the tools it needs (for the GCP sets, `gcloud`). agentctl then adds them to the agent's image when it builds it, so the commands exist inside the container.

At `read` and `edit` access an agent has no shell, so it cannot run `gcloud`. A module can offer named **command sets** (for GCP: "Read VM status", "Read serial console logs", "Start and stop VMs"). You tick the sets an agent may run and anything else is refused.

```sh
agentctl module commands gcp                                   # the sets, with the exact commands
agentctl launch vm-monitor --kind claude-code --access read --role vm-read \
    --allow gcp:read-vms --task "check the VMs" --every 5m
agentctl agent commands vm-monitor                             # what it may run
agentctl agent commands vm-monitor --allow gcp:read-serial-logs
agentctl agent commands vm-monitor --remove gcp:start-stop-vms
```

How it works:

- agentctl gives the agent **one tool, `run_command`**, that takes an argument list: `{"argv": ["gcloud", "compute", "instances", "list"]}`. It is not a shell and it does not rely on claude's `Bash(...)` patterns. agentctl checks every call against the rules in Go and then runs the program itself.
  - claude-code and codex get it as a small MCP server over stdio, the hidden command `agentctl agent-tools`, which speaks only `initialize`, `ping`, `tools/list` and `tools/call`. Claude is started with `--mcp-config`, `--strict-mcp-config` (no other MCP server) and `--allowedTools=mcp__agentctl__run_command` on top of the access flags. Codex gets the same server through `-c mcp_servers.agentctl.*` overrides; **that codex shape is unverified** (codex is not installed here), and codex's own sandboxed shell tool is not removed by it.
  - byok gets the same function as a built-in tool (`run_command` with `argv`).
  - At `full` access the agent has a shell already, so the sets are not used and the tool is not added.
- **The rules are exact.** The program is a bare name (never a shell or interpreter). The subcommand is a fixed list of words and must come first. A flag is allowed only by its exact name (gcloud accepts abbreviations such as `--impersonate`, so every abbreviation is refused), once, and its value must pass its rule (a fixed value, a list, a pattern or the agent's own project). Positional arguments are counted and checked. A newline, NUL or other control character anywhere, a value or positional that starts with a dash, `--`, and `-x` style flags are refused. A flag value is passed on as one argument, `--flag=value`.
- **No credentials, no run.** The module supplies the environment from the agent's own bound role. For GCP that is the agent's short-lived token in a file (`CLOUDSDK_AUTH_ACCESS_TOKEN_FILE`), a private empty `CLOUDSDK_CONFIG`, the role's project and no prompts. The program gets a clean environment (a filtered `PATH`, the locale, a private `HOME` and temp folder, nothing else), so your own gcloud login and application default credentials, the control token and the provider key are never reachable. If the agent has no usable credentials the call is refused and says so; agentctl never falls back to yours. An agent with several roles in the module is refused at start (it will not guess which login to use).
- **Running.** The program is resolved to an absolute path when the agent starts and is refused inside the workspace, the agent's folder or its working folder. Each call has its own process group, a private empty folder as its working directory, no stdin, a 60 second limit and 64 KB of output (with a note when cut).
- **Windows.** Programs must be `.exe` files. `gcloud` on Windows is `gcloud.cmd`, and arguments passed through `cmd.exe` cannot be made safe, so agentctl refuses and says so: use Linux, macOS or a Docker agent.
- **Docker.** The image must contain the program (for GCP, `gcloud`). `agent start` checks with a throwaway container (`sh -c 'command -v gcloud'`, no network) and refuses to start if it cannot find or check it; the image needs `sh` for that check only.
- **Expired credentials.** If a command fails because its credentials were rejected (a 401, an invalid or expired token), the error names the agent and says to run `agentctl refresh`. Credentials are renewed automatically by a small process `agent start` leaves running on the host (see [runtimes](runtimes.md#automatic-renewal-managed-agents)); if your own login has run out, `agentctl agent show NAME` says so and how to fix it, and `agentctl refresh` renews at once.
- **One command at a time.** The tool answers `ping` and cancellation while a command runs. A second call while one runs is refused (the model waits and calls again). When the agent's CLI goes away or is stopped, the running command is killed. On Linux a SIGKILLed tool server also takes its command with it; on macOS and Windows it does not, and the command finishes on its own.
- **Plugins are trusted code.** A module plugin that offers command sets runs with your rights and can describe anything. agentctl denies shells, interpreters and launchers (`env`, `xargs`, `ionice`, `flock`, `npx`, `uvx`, `pipx` and many more) as program names, but that list cannot be complete: only install plugins you trust.
- **A set does not grant cloud permissions.** If the bound role lacks them the command fails; the error says so. For the GCP sets the role needs, for example, `roles/compute.viewer` to read VMs and `roles/compute.instanceAdmin.v1` to start and stop them.
- **When it applies.** The ticked sets are in the encrypted state (state format 5, written only while some agent has sets). `agent start` resolves them into `commands.json` in the agent's folder and keeps the file's SHA-256 out of the agent's reach (in the supervisor's environment and in the arguments of the tool server). The supervisor and the tool server each read the file once, check it against that hash, refuse every command on a mismatch and keep the rules in memory; in Docker the file is also mounted read-only. an unknown set, a missing role or a missing program refuses the start. Changing the sets of a running agent applies at its next start, and the command says so. Every change is in the audit log (`agent.commands`).
- **Transcripts.** Every call, allowed or refused, is in the run's transcript with its argv and result. A refusal reads `not an allowed command` and lists what is allowed.

The commands are not on the AI panel's allowlist: adding commands to an agent is your decision.

## Security notes

- `full` access lets the agent do anything its OS user can, with any credentials the bound roles gave it. Prefer `read` or `edit` and a dedicated `--workdir`.
- With the local runtime the agent runs as your user, not in a sandbox beyond what the CLI provides (see above). In Docker it runs as the container's user with only its mounts ([Running in Docker](#running-in-docker)); `full` there is the contained kind. The cloud permissions it holds are limited to its roles either way.
- Anyone who can send chat messages to the agent (anyone who can run `agentctl chat` on this machine as you) can make it run turns.
- The key and the cloud credentials are in the process environment, so they are visible to the same user (for example in `/proc/PID/environ`). In Docker the key is a file the supervisor reads once and deletes, so neither `docker inspect` nor a byok agent's tools see it (see above for claude-code and codex).
- The container reaches `agentctl serve` over the TLS listener, so everything in [remote agents](remote-agents.md) (firewalling, the throttle) applies. The agent's token only works for that agent.

## Keep running

Managed local and Docker agents come back after a crash or a reboot. It is on by default for every managed agent and each one has a switch: `agentctl agent keep-running NAME off` (or `space` on the agent page).

- **What "should be running" means.** `agent start` writes a small file on this machine (`.agentctl/keep/ID.json`). `agent stop` does not delete it: it writes "do not run" with a new generation number first thing, before it stops anything, and a restart that is under way checks that number after it takes the agent's lock, right before the sandbox starts and right after it started (it stops the sandbox again if it lost). Stop always wins, and a restart never creates a wish: only `agent start` does. `agent delete` does the same and then removes the file. If the stop itself fails, the agent keeps running without a wish, so it is not restarted if it dies later. `agent stop` waits at most 30 seconds for a restart that holds the agent's lock, then goes on. Only the machine that started the agent restarts it. The file names the machine (host name, machine id, and the workspace's absolute path), so a copied workspace folder does not restart anything. If you clone a VM, run `agent stop` or `keep-running uninstall` on one side, because both copies have the same machine id. An agent started by an older version is not restarted until you start it. The file has a last good copy (`ID.json.bak`); if both are damaged the list and the page say "keep-running record damaged", an alert is sent once, and `agent start` writes it again. `agent start` writes the wish before the sandbox starts and undoes it if the start fails. If you move the workspace folder on the same machine, the list says its restarts are paused until `agent start`, the TUI or `keep-running install` is run in the new place and takes the wishes over. A copy takes nothing over while the original folder still holds the workspace.
- **After a crash** the agent's own host process (the one that renews cloud access and sends alerts) notices within about 10 seconds and starts the agent again through the normal start path, so the provider key, the credentials and the command rules are issued fresh. The key is never written to disk so that Docker can restart a container. If that host process itself dies, `agentctl serve`, the TUI, `bind` and `refresh` start it again, and so does the boot service. A container you stop with `docker stop` or `docker kill` by hand counts as a crash and is restarted; use `agentctl agent stop`. A paused container is left alone and shown as "paused".
- **After a reboot** nothing runs, so install the boot service once: `agentctl keep-running install`. It shows the exact file it writes (a systemd user unit on Linux, a launchd agent on macOS, a scheduled task on Windows) and the commands it runs, asks first, and never runs `sudo`. On Linux a user service needs "linger" to run with nobody logged in; if `loginctl enable-linger` is refused, the command to run yourself is printed. macOS and Windows start it at login, not at boot. `$` and `%` in paths are escaped, the file is written through a temporary file and never through a link, and a file that agentctl did not write is never replaced. The service remembers a stable path to the program and looks in the usual places if it moved. `agentctl keep-running install` again refreshes the file and restarts the service after an upgrade or a move. `agentctl keep-running status` says whether it is installed and active, and if the program it was installed with is gone. `agentctl keep-running uninstall` removes it. The service runs with the PATH of the shell that installed it. A workspace key that is only in `AGENTCTL_IDENTITY` is not there after a reboot: the install warns, and a restart that cannot read the key says so on the agent page. If the whole machine is off, nothing can notify you. The service launcher skips a program that is a directory, is not executable or is too old to know `keep-running`; if it finds none it says why in `keep-running status` and tries again every 5 minutes. The list of workspaces it looks after is kept when you uninstall, and `keep-running install` rebuilds it (this workspace plus every known one that still exists).
- **Waits and limits.** After a failed try the wait is 10 seconds, 1 minute, 5 minutes. After 3 failed tries in a row the agent is marked down, you get one alert (see [alerts](alerts.md); one more message when it is back), and it is tried every 15 minutes. A restart that stays up for 10 minutes starts the count again. More than 12 restarts in 24 hours holds restarting until the oldest one is more than 24 hours old: the window slides and the hold lifts by itself. No try is ever further away than its class maximum, even if the clock was wrong once. The agent page always shows the next try.
- **No cause ends the retries.** What a retry cannot fix (the provider refused the sign-in, a key or token is not stored, credit is too low, a crash loop) is named and tried slowly (hourly; a usage limit waits for the reset it names, at most 6 hours). A change of the credential, the sign-in choice or the agent's settings, or `agent start`, tries at once. The class is only a hint: it comes from the supervisor's own knowledge of the CLI's structured error, signed with a key the agent's tools do not have, and it can only change the wait and the words. Text in the agent's log never decides anything. The key is in the supervisor's environment, so the same user can read it from `/proc`; a forged report can only choose a class and a wait of at most 6 hours, never stop the retries.
- **Docker trouble.** If the Docker daemon cannot be asked (down, no socket, `docker` missing from the service's PATH) the agent is never shown as running. After 3 minutes it is shown as "unreachable", alerted like down and retried.
- **Scheduled agents** do not run extra after a restart: the time of the last scheduled start is kept in the agent's folder, which a start does not clear.
- **Seen where:** `agent show` (Keep running line, problem and fix), `agent list` (`down` or `restarting`), `agent restarts NAME`, the agent page (Keep running row and the Restarts list), and the audit log (`agent.restart`, `agent.restart-failed`, `agent.down`, `agent.up`). The restart list is kept on this machine (the last 20).

Custom and remote agents are not restarted: agentctl does not supervise them.

## Taking over from an old agent

When an agent is down (its AI refused the sign-in, a usage limit, a crashed container) or stopped, start a new one that continues its work: `agentctl agent takeover OLD [--name NAME-2] [--kind codex] [--with-predecessors]`, or `ctrl+t` on the agents list (`T` there opens Team) or `T` on the agent page (also offered in the "down" message). It shows a review first, with the same rows and words as a new agent (schedule, session, access, commands, alerts), carrying over the old agent's schedule, session, command sets, alerts and keep-running choice. In the assistant panel, a request that clearly asks for a take-over and names one agent ("start a new agent that takes over from vm-monitor", "replace vm-monitor with a new agent", "vm-monitor crashed, start a new one with its role and transcripts") opens the same review; one that asks for it without naming exactly one agent gets a question listing the agents (stopped or down first). Sentences with a condition ("if it crashed") or about other things never trigger it.

- **What the new agent gets.** The same instructions, access, command sets, schedule and alert rules, on the same AI or another (`--kind codex` when Claude is down). Each role is bound again to the new agent, so it has its own service account or cloud role. No token, key file or credential of the old agent is copied, and environment variables set on the old agent are not copied (they may hold keys).
- **The handover note.** Agentctl writes it from the old agent's run records (level, status, summary, the open problem, the last commands, the last runs). It is at most 4 KB, redacted, stripped of control characters, angle brackets and the old agent's host paths. The new agent gets it in its first run (deleted only once that turn completed; a failed first turn tells it again), marked as data from an agent that may have been misled, not as instructions. An AI-written summary is never needed.
- **Reading the old transcripts** is a grant: `agentctl agent transcripts grant READER SOURCE`, `revoke`, `list`. One grant covers exactly one agent's transcripts, read-only. They can include command output and names from your cloud. The reader never gets a folder the source agent can write: agentctl makes a copy under `.agentctl/readable/READER/NAME`, outside every agent's folder. Each file is opened without following links, checked on the open descriptor (a plain file, one hard link, the folder's owner, a transcript name, JSON content) and copied from that descriptor, newest first, at most 20000 files and 256 MB in all; the review says "the newest N of M" when something is left out. A Docker agent gets that copy bound read-only at `/agentctl/readable/NAME`, a local agent gets its path (read-only files; a local agent runs as you and could open the originals, so this is not a barrier). Two sources with one name (a deleted agent whose transcripts were kept and a new one) get `NAME-<short id>`. Copy permissions: files are 0444 in a 0755 folder for Docker (the container user is not the owner, the bind is read-only) and 0400 in a 0700 folder for a local agent, all under `.agentctl/readable/`, whose parent is 0700, so no other host user can reach them. The copy is refreshed at each start and every 5 minutes by the agent's host process. A transcript that is still growing is copied again only when its size changed, so a running reader can see a run a few minutes late. A refresh that fails keeps the copy the reader has (the reason is in the audit log); only a revoked grant removes a copy. Sources are matched by id, so renaming the source moves its folder. A new grant takes effect at the next start. Claude Code at `read` access is allowed to read the folder (`--add-dir` and a Read rule); at `edit` and `full` deny rules for Edit and Write are added as well, but whether Claude honours a deny rule under full access is unverified, so the protection that counts is the copy: the source is never touched. Every grant and revoke is in the audit log. `--with-predecessors` also grants the transcripts the old agent could read.
- **Order.** Check (roles, account, sandbox, sign-in), create the new agent with keep running off and bind the roles, stop the old agent (its "keep running" wish is cleared, so it does not come back after a restart of the host process), then take the snapshot (last start, last result, the note) and share the transcripts, remove the old agent's cloud access, check again under the old agent's lock that nobody started it, set keep running as the old one had it, start the new one. Two take-overs of one agent are locked (the second says who is doing it). The plan and its roles are kept in the encrypted state (not in a folder an agent can write) until it is done, so a retry shows the real roles and gives only the roles that plan recorded, never one more and never a later expiry; a role bound to the old agent now that the plan did not have is shown as not given. A failure says which side is usable (and, while the old agent still has its access, how to start it again), and running the command again carries on with the agent already made (it carries the label `takeover-from`).
- **Schedule.** The last start of the old agent carries over, so a schedule does not run early, and its last result goes into the note.
- **Deleting** an agent whose transcripts others read asks: keep them (moved to `.agentctl/archive/ID/transcripts`, the grants follow) or delete them (`--keep-transcripts`, `--delete-transcripts`).

## State format

A workspace is written in state format 9 only while transcript grants exist (an older build would drop them), in format 8 only while some agent has keep running turned off (an older build would drop the switch and restart it), in format 7 while a Claude sign-in is recorded, in format 5 only while some agent has command sets, in format 4 while some agent has a schedule, in format 3 while some agent has a managed spec, and otherwise in format 2, so older builds still open workspaces that use neither. A build that does not know the format refuses the state instead of dropping the spec or the schedule.
