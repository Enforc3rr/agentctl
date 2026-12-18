# AI setup assistant

Ask Claude Code, Codex or a model of your own to help set agentctl up:

```sh
agentctl assist "set up AWS for my deploy bot with S3 read access"
```

or press `A` in the TUI. A request to deploy a new agent goes to the [deploy planner](#the-deploy-planner); anything else goes to the assistant below, which proposes agentctl commands. You approve each one.

## The deploy planner

"Deploy an agent for me with AWS access that reads all the resources" asks the model one thing: is this a new agent (`deploy`) or something else (`other`)? For `other` the request is handed to the assistant described in the rest of this page. For `deploy` the model returns JSON: the modules involved, the agent kind, runtime, model and name, the instructions it drafted for the new agent, the answers it can already infer, and at most 3 extra questions of its own. agentctl checks every field. A module, question id or option value that is not in agentctl's own lists is dropped and the question is asked instead; the answer to a picker question (an AWS account) must be one of the listed choices and a choice that needs your consent is never accepted from the model.

Then agentctl asks what is left, in this order: the agent (kind; where it runs when Docker is available; the services it needs when the request named none), then for each module its own questions (see [writing a module](writing-a-module.md#module-flows)), then a role question per module, then the model's extra questions. The role question lists existing roles that fit ("Use s3-read · existing · only one bucket"), then "Create <name> · new" built from your answers, then the module's presets. A new role goes through the role designer's review (plan 0030): errors block the plan, warnings are shown and accepted by confirming it.

The result is a **plan**: the agent (a new agent is created stopped unless you turn start on), the new roles, the roles it is given, the steps in order, the equivalent `agentctl` commands, warnings and errors. Nothing exists until you confirm (`ctrl+s` in the TUI; a `y` in the CLI, or `--yes`). Warnings are separate: Execute refuses a plan with warnings until they are accepted (the panel's accept, a `y` to "Accept these warnings?", or `--accept-warnings`; `--yes` alone never accepts them; `--yes` does also agree to send the assistant's context for a request that is not a new agent), and Execute only runs the exact plan you were shown, so a plan that changed in the meantime is refused and shown again. A follow-up from the model never changes an answer you gave on its own: it is asked as a yes/no question. A request for the general assistant asks first, because it sends a larger view of your workspace. Confirming creates the roles with the same code as `agentctl role create`, then the agent and its grants as `agentctl launch --no-start` does, then starts it if you asked. It stops at the first failure and reports what was already created; cancelling before the confirm leaves nothing. Every step is audited as `plan.execute` (agent name, step, a hash of your request; never the instructions or the request).

When the user names no account (or cluster, project, organisation), the planner fills the module's connection question from the default on this machine and says so ("I'll use your default AWS account, prod (111111111111). Say "use dev" to pick another."). An answer the user gives always wins. The model's context lists each module's connections and the default (names, ids and labels only, never details or secrets). The plan fingerprint covers the role specs, so a role pinned to another account is a different plan.

Typing text after the plan is ready ("make it read-only") goes back to the model with the current answers; it can change answers, which re-asks the affected questions. Roles that need a risky profile lookup (AWS profiles whose account is only known after running their credentials command) ask for an explicit yes before running anything. Choosing an account that is not in the AWS settings yet asks to add it; the entry becomes the first step of the plan, the role is checked against it in memory, and nothing is written until you confirm.

What is sent is the planner's system rules, the names (not specs) of your agents and roles, each module's questions, and your request, all redacted like everything else on this page; `--show-context` prints it. Limits: 25 model calls per conversation, 32 KiB read from an answer. `agentctl assist` asks the questions as prompts and prints the plan; without a terminal it prints the first question or the plan and stops, and never creates anything.

## What it can and cannot do

- **Proposals only.** The model gets text and answers with text, in every backend. It has no tools, no shell and no files. It answers with JSON steps; agentctl does the rest.
- **An allowlist in code** (`internal/app/assist_allow.go`). Only listed commands with listed flags can run: agent create/list/show/start/stop/delete, role create/update/list/show/add/remove/delete, bind, unbind, perms, catalog, who, unused, module list/info, config show/set/unset, doctor, audit, whoami, team list, orphan list, sync. Refused for good: `agent-run`, `heartbeat`, `join`, `serve`, `tui`, `assist`, `run`, `creds`, `launch`, every `secret` and `provider` command, `team add|remove`, `module trust`, `agent enroll|rotate-token|revoke`, `init`, `--yes`, and the flags that smuggle code, files, hosts or trust: `--task`, `--image`, `--cmd`, `--arg`, `--env`, `--base-url`, `--spec-file`, `--workdir`, `--adopt`, `--access full`. The command reference the model sees is generated from the same table. A flag may be given once (except `--set`, `--unset`, `--label`), and a switch never takes a value (`--dry-run=false` is refused), so the risk shown is the risk that runs. The line is also parsed by agentctl's real command and refused if the two parsers disagree.
- **`config set` is a per-key allow-list**, not a deny-list. The assistant may set only `modules.aws.region`, `modules.gcp.project`, `clock_in.interval` and `clock_in.token_grace` (values must match a strict pattern), and unset only those. Every other key is refused, among them endpoints, `server`, `api_url`, `kubeconfig`, `insecure`, `context`, `profile`, `trust_principal`, `accounts`, `*_arn`, `*_env`, `runtime.*`, `control.*`: they can redirect credentials or trust or run code. The refusal tells you to change them yourself in Settings (`S`) or with `agentctl config set`.
- **What the screen shows is what runs.** A command or explanation with a control, bidi or invisible character, or invalid UTF-8, is refused (shown escaped). The TUI wraps the whole command and never truncates it.
- **No shell.** An approved step runs in the same process through the normal command tree, with the arguments as a list.
- **You approve every step**: approve, skip, edit (checked again) or stop. In the TUI only `y` approves (not `enter`). Steps that grant, delete, start or sync need a second confirmation that says exactly what happens: the role's spec for a bind, the command an agent will run for a start; roles with administrator or wildcard access and `agent start` are marked HIGH RISK. agentctl adds `--yes` itself only after that. At most 20 approved steps and 25 model calls per session; 6 answers in a row without a step that can run end it.
- **Secrets stay out.** Any argument that looks like a key or contains a stored secret is refused. When a step needs a key, the model asks for it ("needs secret") and you type it into a hidden field; it is stored like `agentctl provider set` and the model only learns that it is set. If a secret of that name already exists, you are asked separately, in words, whether to replace it.
- **Audit.** Each approved step is logged as `assist.run` with its command line.

## What is sent

The system rules, your request, and a redacted view of the workspace: `agentctl.yaml` without recipients and with secret-looking values replaced, agent names, kinds, runtimes and status, role names, modules, descriptions and specs, bindings, module names, `agentctl doctor` output, whether each provider key is set (never a value), and the command reference. Every string passes through a redactor that removes stored secrets, secret-like environment variables, credentials in `agentctl.yaml`, operator, agent and join tokens, TLS keys and token patterns. Step output fed back to the model (including `config show` and `--json`) is redacted by key (`token: ...`, `"private_key": ...`) as well as by value, and capped at 4 KB. `--show-context` (CLI) or `tab` (TUI) shows exactly this before the first request, and nothing is sent until you say so. Treat the choice of backend as the real trust decision: what is above goes to that provider.

## Backends

`--backend auto` (default) takes the first of: the `claude` CLI, a stored provider key (anthropic, then openai or openrouter with `--model`). It never picks codex.

| Backend | How it is called |
|---|---|
| `claude` | `claude -p --output-format json --setting-sources "" --tools "" --strict-mcp-config --mcp-config '{"mcpServers":{}}' --disable-slash-commands --permission-mode dontAsk --no-session-persistence`, prompt on stdin, empty temp directory, an environment of only PATH, HOME, locale, proxy and CA settings and the Anthropic login variables (nothing else) |
| `codex` (opt-in) | `codex exec --skip-git-repo-check --sandbox read-only --ephemeral --output-last-message FILE -`, empty temp directory, the same kind of allow-listed environment (PATH, HOME, locale, proxy and CA, `OPENAI_API_KEY`, `CODEX_HOME`). The flags are unverified: codex was not installed when this was written |
| `anthropic`, `openai`, `openrouter` | the provider API with the stored key, no tools; anthropic defaults to `claude-opus-5-5` |

## Without a terminal

`agentctl assist --yes "..."` prints the proposals (and what the allowlist says about each) and runs nothing.

## Codex needs a warning and a yes

Codex's read-only sandbox can still read any file your user can (your agentctl identity, `~/.aws`, `~/.ssh`) and send it to OpenAI if something in the workspace tricks it. Claude and the API-key backends cannot read files. So codex is never chosen automatically. `--backend codex` (CLI) or `b` on the review screen (TUI) shows that warning and needs an explicit yes every session. Without a terminal, `--backend codex` fails unless `--allow-file-access` is also given.
