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
| `byok` | a built-in agent loop that calls `--provider` (`anthropic`, `openai`, `openrouter`) with `--model` | not built yet: you can create one, but `agent start` fails with "byok driver not built yet" |

Managed agents run with the local runtime only (docker and none are refused: "managed agents run locally for now") and take no `--cmd`. An agent is managed when it has a managed spec: `launch`, or `agent create` with `--kind codex|byok` or any of `--provider --model --task --access --arg`. A plain `agent create x --kind claude-code -- claude ...` stays an ordinary agent that runs your own command.

Flags (on `launch` and `agent create`): `--model`, `--provider` (byok), `--task TEXT` (a first instruction, handled once the first time the agent starts, like a first chat message), `--access read|edit|full` (default `edit`), `--arg ARG` (repeatable, appended to the claude/codex command line), `--workdir DIR` (default: a private `work` folder in the agent's state).

## Access levels

Access is what the agent's own tools may do on this machine. It is separate from the cloud permissions that come from its bound roles.

| Access | claude-code | codex |
|---|---|---|
| `read` | `--allowedTools=Read,Grep,Glob --disallowedTools=Bash,Edit,Write,NotebookEdit` | `--sandbox read-only` |
| `edit` | `--permission-mode acceptEdits` | `--full-auto` |
| `full` | `--dangerously-skip-permissions` | `--dangerously-bypass-approvals-and-sandbox` |

`--arg` values come last, so they can change or override these; that is on you. The Claude Code flags were checked against claude 2.1.x. **The Codex flags (`exec`, `--skip-git-repo-check`, `--json`, `--output-last-message`, `exec resume`, the access flags) follow the Codex docs from memory and were not verified against a real install**; they are all in `codexArgs` in `internal/agentrun/codex.go`, and the tests use a fake `codex`.

In print mode neither CLI can ask you to approve a tool, so with `read` anything beyond the allowed tools is simply refused, and with `edit` a shell command is refused unless you allow it (for example `--arg --allowedTools=Bash(git status)`).

## How it runs

`agent start` starts a hidden supervisor, `agentctl agent-run AGENT_ID`, detached like any local agent, with its output in the agent's `agent.log` (`agentctl agent logs NAME`). The binary path is looked up at every start and never stored. The supervisor:

- clocks in with heartbeats (`working` while a turn runs, `idle` while it waits);
- runs the first `--task` once, then waits for chat messages (long poll like `agentctl inbox --wait 25s`); messages that arrive together become one prompt;
- runs one turn through the driver and sends the reply. Replies are cut at 15000 bytes with a note. If a turn fails, the operator sees "(turn failed; see agent.log)" and the details go only to the log. A failed turn is never retried (it may have had side effects). Delivery is at most once, as for `examples/chat/claude-code/run.sh`: a message being worked on when the agent is killed is not offered again;
- keeps the CLI's session id in the agent's folder, so the first message starts a session and later ones resume it, also after a restart;
- when `agentctl serve` is not running, retries with a growing delay and logs that once. Start `serve` and the agent picks up;
- exits on SIGTERM or Ctrl-C. `agent stop` signals the whole process group, so the `claude`/`codex` child dies with it.

The CLI child gets the supervisor's environment without any `AGENTCTL_*` variable, so a tool it runs cannot read or answer the chat.

`agentctl agent start` fails at once, before anything is launched, if the CLI is not on PATH or a byok key is missing.

## Provider keys

```sh
agentctl provider set openai                       # hidden prompt on a terminal, else stdin
printf %s "$KEY" | agentctl provider set anthropic
agentctl provider set openrouter --from-env OPENROUTER_API_KEY
agentctl provider list                             # which are set, with the last 4 characters
agentctl provider remove openai
```

Keys are stored in the encrypted state (`state.age`) in `State.Secrets` as `provider/<name>`, so **everyone who can decrypt the workspace can read them**, and a leaked identity file leaks them. Setting and removing are in the audit log without the value. Modules and plugins cannot read `provider/*` secrets.

At start the key goes only into the supervisor's environment: `ANTHROPIC_API_KEY` for `claude-code` if an anthropic key is stored, `OPENAI_API_KEY` for `codex` if an openai key is stored, `AGENTCTL_LLM_API_KEY` for `byok` (used by the built-in loop, which is not built yet). Without a stored key, `claude` and `codex` use the operator's own login (HOME is kept in the agent's environment; your shell's `ANTHROPIC_API_KEY` is not). Keys are never written to a file or the log and never put on a command line.

`agentctl doctor` reports whether `claude` and `codex` are on PATH and which keys are set (never the values).

## Security notes

- `full` access lets the agent do anything its OS user can, with any credentials the bound roles gave it. Prefer `read` or `edit` and a dedicated `--workdir`.
- The agent runs as your user, not in a sandbox beyond what the CLI provides. The cloud permissions it holds are still limited to its roles.
- Anyone who can send chat messages to the agent (anyone who can run `agentctl chat` on this machine as you) can make it run turns.
- The key and the cloud credentials are in the process environment, so they are visible to the same user (for example in `/proc/PID/environ`).
