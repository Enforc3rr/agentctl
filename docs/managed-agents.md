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

Managed agents run with the local runtime only (docker and none are refused: "managed agents run locally for now") and take no `--cmd`. An agent is managed when it has a managed spec: `launch`, or `agent create` with `--kind codex|byok` or any of `--provider --model --task --access --arg`. A plain `agent create x --kind claude-code|codex|byok -- cmd ...` (a command and none of the managed flags) stays an ordinary agent that runs your own command.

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

- In `read` and `edit`, claude's file tools are confined to the working folder, and the default folder (`<agent folder>/work`) holds no credentials or tokens; a `--workdir` that contains or lies inside the workspace's `.agentctl` folder is refused. This relies on claude honouring its own restrictions.
- In `full` (and in codex `full`), the agent can read any file your user can read: your age identity, `.agentctl/operator-token`, other agents' credentials and tokens, `~/.ssh`. With the operator token it can answer as the operator. Treat `full` as handing it your account.
- The supervisor strips `AGENTCTL_*` from the child's environment, which only keeps the chat token out of accidental reach; it does not stop a tool that can read files.

Docker support for managed agents is the planned fix: a container would give the agent only its credentials folder and working folder.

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
agentctl provider set openrouter --from-env OPENROUTER_API_KEY
agentctl provider list                             # which are set, with the last 4 characters
agentctl provider remove openai
```

Keys are stored in the encrypted state (`state.age`) in `State.Secrets` as `provider/<name>`, so **everyone who can decrypt the workspace can read them**, and a leaked identity file leaks them. Setting and removing are in the audit log without the value. Modules and plugins cannot read `provider/*` secrets.

At start the key goes only into the supervisor's environment: `ANTHROPIC_API_KEY` for `claude-code` if an anthropic key is stored, `OPENAI_API_KEY` for `codex` if an openai key is stored, `AGENTCTL_LLM_API_KEY` for `byok` (read by the built-in loop, which removes it from the environment of the commands it runs). Without a stored key, `claude` and `codex` use the operator's own login (HOME is kept in the agent's environment; your shell's `ANTHROPIC_API_KEY` is not). Keys are never written to a file or the log and never put on a command line. `provider list` shows only set or not set and when; `secret set provider/NAME` is refused (use `provider set`).

**A key passed to claude or codex is visible to the tools the agent runs.** With `edit` or `full` (and codex), `env` or `curl` run by the agent can read it and could print it into a chat reply, which is stored in the chat log. Where you can, store no key and let the CLI use your own login.

`agentctl doctor` reports whether `claude` and `codex` are on PATH and which keys are set (never the values).

## Security notes

- `full` access lets the agent do anything its OS user can, with any credentials the bound roles gave it. Prefer `read` or `edit` and a dedicated `--workdir`.
- The agent runs as your user, not in a sandbox beyond what the CLI provides (see above). The cloud permissions it holds are still limited to its roles.
- Anyone who can send chat messages to the agent (anyone who can run `agentctl chat` on this machine as you) can make it run turns.
- The key and the cloud credentials are in the process environment, so they are visible to the same user (for example in `/proc/PID/environ`).

## State format

A workspace is written in state format 3 only while some agent has a managed spec; otherwise it stays at format 2, so older builds still open workspaces that do not use managed agents. A build that knows only format 2 refuses a format 3 state instead of dropping the spec.
