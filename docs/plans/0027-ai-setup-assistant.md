# AI setup assistant (TUI and agentctl assist)

- **PR:** #27 (branch `ai-assist`)
- **Status:** ready for review
- **Area:** `internal/app` (new `assist*.go`), `internal/agentrun` (one-shot ask), `internal/cli` (`assist`), `internal/tui` (`assist.go`), `docs/assistant.md`, `docs/tui.md`

## Goal

The maintainer wants Claude Code, Codex or a model of their own to help set agentctl up ("set up AWS for my deploy bot with S3 read access") from the TUI (key `A`) and from the CLI (`agentctl assist [PROMPT]`). Handing a model the keys to the workspace would be a bad trade, so the design is security first: the model only proposes, agentctl decides what may run, and the user approves every step.

## Design

**Proposals only.** The model gets text and returns text. It has no tools in any backend. Its answer is one JSON object: `{"message": "...", "steps": [{"argv": ["role","create",...], "why": "..."} | {"needs_secret": {"kind":"provider","name":"anthropic"}, "why": "..."}], "done": false}`. Anything else is shown as a message and runs nothing.

**Allowlist in code** (`internal/app/assist_allow.go`). A table of command paths, each with its allowed flags (name, short form, takes a value), a positional-argument range and a risk. Parsing is strict and our own: single-dash tokens must be a listed short flag, `--` is refused, `--flag=value` is split, an unlisted flag or command is refused with the reason (which is also fed back to the model). Allowed: `agent create|list|show|start|stop|delete`, `role create|update|list|show|add|remove|delete`, `bind`, `unbind`, `perms`, `catalog`, `who`, `unused`, `module list|info`, `config show|set|unset`, `doctor`, `audit`, `whoami`, `team list`, `provider list`, `orphan list`, `sync`. Everything else is refused, notably `agent-run`, `heartbeat`, `join`, `serve`, `tui`, `assist`, `run`, `creds`, `launch`, `secret *`, `provider set|remove`, `team add|remove`, `keygen`, `init`, `--yes/-y`, `--json` is allowed. Flags that smuggle code, files, hosts or secrets are refused on the commands that have them: `--cmd`, `--arg`, `--env`, `--base-url`, `--spec-file`, `--workdir`, `--agentctl-binary`, `--container-user`, `--access full`. `config set` refuses keys that look like secrets (token, key, secret, password, private, except names ending `_env`). Every argument is also refused if it contains a stored secret value or looks like a key (`sk-`, `ghp_`, `github_pat_`, `AKIA...`, PEM blocks, `Bearer ...`), so a model that somehow learned a secret cannot pass it to a command.

**No shell, in-process.** An approved step runs through `cli.NewRoot()` with `SetArgs`, output captured, stdin empty. It never goes through `sh`. `app` cannot import `cli`, so `cli` registers the runner (`app.AssistRunner`), the doctor report (`app.AssistDoctor`) the same way `TUIFunc` is set. `--yes` is added by agentctl only for steps the user confirmed (the extra modal), never accepted from the model.

**Approval per step.** The loop is a state machine in `app` (`AssistSession`): `Ask` returns a turn with steps; each step is `Checked` (allowlist) and then waits for the front end to `Approve`, `Skip`, `Edit` (new argv, validated again) or `Stop`. Steps with risk "confirm" (delete, unbind, role remove, config unset, bind, agent start, sync without `--check`) need a second confirmation. The step's output (capped at 4 KB, redacted) goes back to the model on the next turn. At most 20 steps per session, 6 turns without a runnable step end it.

**Secrets never reach the model.** Context sent: `agentctl.yaml` with values of secret-looking keys redacted, agent names, kinds, runtimes and status (no ids of tokens), role names, modules and descriptions, bindings, the module list, `agentctl doctor` output, whether each provider key and secret is "set" or "not set", and the allowlisted command reference (generated from the allowlist table). Everything is passed through `Redact`, which also removes every stored secret value, provider key and environment variable whose name has KEY/TOKEN/SECRET/PASSWORD. Step output is redacted the same way. When a step needs a secret the model returns `needs_secret`; agentctl opens a masked field (TUI) or a hidden prompt (CLI) and stores it with the same code as `provider set`. The value is never echoed, logged or sent back; the model is told only "set".

**Show what is sent.** `AssistSession.Preview` returns the exact system prompt and context. The TUI shows a summary and expands it with `tab` before the first request; the CLI prints the summary and asks to send (`--show-context` prints it all, `--yes` skips the question, a non-terminal never runs steps: it prints the proposals only).

**Backends** (`internal/app/assist_backend.go`, `--backend auto|claude|codex|anthropic|openai|openrouter`; auto takes the first available: claude on PATH, codex on PATH, then a provider key in the order anthropic, openai, openrouter).
- claude: `claude -p --output-format json --setting-sources user --tools "" --permission-mode dontAsk --no-session-persistence`, prompt on stdin, run in an empty temp dir. Flags checked against `claude --help` on this machine.
- codex: `codex exec --skip-git-repo-check --sandbox read-only --ephemeral --output-last-message FILE -` in an empty temp dir. Codex is not installed here, so these flags follow the docs from memory and cannot be verified (same note as `internal/agentrun/codex.go`); they all live in `codexAssistArgs`.
- BYOK: `agentrun.Ask` (new, exported) calls the existing anthropic/openai/openrouter clients with no tools; default model `claude-opus-5-5`, `--model` overrides, openai and openrouter need `--model`. The key comes from the encrypted state and only leaves in the provider's auth header.

**Audit.** Each run step writes `assist.run` with the approved argv (already free of secrets by the checks above); refused and skipped steps are not logged except the stop.

**TUI.** Screen `assist` (own file `internal/tui/assist.go`), opened with `A` from the agents screen: prompt, context preview, steps with `y` approve, `n` skip, `e` edit, `s` stop, then the transcript. The masked secret field is a minimal form with `EchoPassword`.

## Items

- [x] 0. This plan.
- [x] 1. `agentrun.Ask`: one-shot provider call without tools (omit `tools` when empty).
- [x] 2. Allowlist and validator (`assist_allow.go`) with tests, including a test that every listed flag exists on the real cobra command.
- [x] 3. Redaction and context builder (`assist_context.go`), `Preview`.
- [x] 4. Backends (claude, codex, BYOK) and auto-pick.
- [x] 5. Session loop: parse proposals, check, approve/skip/edit/stop, feed back, limits, audit, secret steps.
- [x] 6. `cli`: `agentctl assist`, runner/doctor registration, regenerate reference.
- [x] 7. TUI screen `A`, tests with key messages.
- [x] 8. `docs/assistant.md`, `docs/tui.md`, codemap, index row.
- [x] 9. tmux walkthrough with a fake `claude` and the gates.

## Out of scope

Letting the model run anything on its own, tool use or MCP for the model, streaming the model's reply, remembering a conversation between sessions, and changing secrets from a model's suggestion without the user typing them.

## Review and fixes

- A secret in an argument was first replaced by `[redacted]` before checking, so it would have passed the allowlist. Fixed: the raw answer is checked, only the redacted text is kept in history (`TestAssistSessionFlow`).
- The assistant help rows broke the registry's pinned help test, so the screen has no `?` rows; keys are in `docs/tui.md` and the footer.

## Verification

- Tests: allowlist (allowed, refused, secrets in args, risk, flags exist on the real cobra commands), session (nothing runs unapproved, refused steps cannot be executed, request bodies contain no secrets, audit), httptest anthropic request body, fake `claude` and `codex` scripts on a temp PATH (args, stdin, env, cwd), CLI interactive/no-terminal/secret flows, TUI key-driven happy, skip/edit/stop, error and masked-secret paths. No real LLM or CLI is called.
- Gates: gofmt, vet on linux/windows/darwin, `make lint`, codemap, reference regenerated, `go test -race ./...`.
- tmux walkthrough with a fake `claude`, temp identity: `A`, request, send, `y` created the agent, the refused `secret set` was shown, `assist.run` is in the audit log.
- Not verified: the codex flags (codex not installed), real claude output (flags checked with `claude --help` only), real provider calls.

## Follow-ups

- Reuse the settings screens' masked forms from #25 once merged (this PR carries its own minimal one).
