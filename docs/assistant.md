# AI setup assistant

Ask Claude Code, Codex or a model of your own to help set agentctl up:

```sh
agentctl assist "set up AWS for my deploy bot with S3 read access"
```

or press `A` in the TUI. The assistant proposes agentctl commands. You approve each one.

## What it can and cannot do

- **Proposals only.** The model gets text and answers with text, in every backend. It has no tools, no shell and no files. It answers with JSON steps; agentctl does the rest.
- **An allowlist in code** (`internal/app/assist_allow.go`). Only listed commands with listed flags can run: agent create/list/show/start/stop/delete, role create/update/list/show/add/remove/delete, bind, unbind, perms, catalog, who, unused, module list/info, config show/set/unset, doctor, audit, whoami, team list, provider list, orphan list, sync. Refused for good: `agent-run`, `heartbeat`, `join`, `serve`, `tui`, `assist`, `run`, `creds`, `launch`, `secret *`, `provider set|remove`, `team add|remove`, `init`, `--yes`, and the flags that smuggle code, files or hosts (`--cmd`, `--arg`, `--env`, `--base-url`, `--spec-file`, `--workdir`, `--access full`). `config set` is limited to `modules.*`, `runtime.default` and `runtime.docker_image`, and never to endpoints, files or secret-looking keys. The command reference the model sees is generated from the same table.
- **No shell.** An approved step runs in the same process through the normal command tree, with the arguments as a list.
- **You approve every step**: approve, skip, edit (checked again) or stop. Steps that grant, delete or start something need a second yes; agentctl adds `--yes` itself only after that. At most 20 steps per session.
- **Secrets stay out.** Any argument that looks like a key or contains a stored secret is refused. When a step needs a key, the model asks for it ("needs secret") and you type it into a hidden field; it is stored like `agentctl provider set` and the model only learns that it is set.
- **Audit.** Each approved step is logged as `assist.run` with its command line.

## What is sent

The system rules, your request, and a redacted view of the workspace: `agentctl.yaml` without recipients and with secret-looking values replaced, agent names, kinds, runtimes and status, role names, modules, descriptions and specs, bindings, module names, `agentctl doctor` output, whether each provider key is set (never a value), and the command reference. Every string passes through a redactor that removes stored secrets, secret-like environment variables and token patterns. Step output fed back to the model is capped at 4 KB and redacted too. `--show-context` (CLI) or `tab` (TUI) shows exactly this before the first request, and nothing is sent until you say so. Treat the choice of backend as the real trust decision: what is above goes to that provider.

## Backends

`--backend auto` (default) takes the first of: the `claude` CLI, the `codex` CLI, a stored provider key (anthropic, then openai or openrouter with `--model`).

| Backend | How it is called |
|---|---|
| `claude` | `claude -p --output-format json --setting-sources user --tools "" --permission-mode dontAsk --no-session-persistence`, prompt on stdin, empty temp directory, without `AGENTCTL_*` variables |
| `codex` | `codex exec --skip-git-repo-check --sandbox read-only --ephemeral --output-last-message FILE -`, same directory and environment. These flags are unverified: codex was not installed when this was written |
| `anthropic`, `openai`, `openrouter` | the provider API with the stored key, no tools; anthropic defaults to `claude-opus-5-5` |

## Without a terminal

`agentctl assist --yes "..."` prints the proposals (and what the allowlist says about each) and runs nothing.
