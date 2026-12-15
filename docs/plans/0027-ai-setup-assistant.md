# AI setup assistant (TUI and agentctl assist)

- **PR:** #27 (branch `ai-assist`)
- **Status:** merged (2026-12-14)
- **Area:** `internal/app` (new `assist*.go`), `internal/agentrun` (one-shot ask), `internal/cli` (`assist`), `internal/tui` (`assist.go`), `docs/assistant.md`, `docs/tui.md`

## Goal

The maintainer wants Claude Code, Codex or a model of their own to help set agentctl up ("set up AWS for my deploy bot with S3 read access") from the TUI (key `A`) and from the CLI (`agentctl assist [PROMPT]`). Handing a model the keys to the workspace would be a bad trade, so the design is security first: the model only proposes, agentctl decides what may run, and the user approves every step.

## Design

**Proposals only.** The model gets text and returns text. It has no tools in any backend. Its answer is one JSON object: `{"message": "...", "steps": [{"argv": ["role","create",...], "why": "..."} | {"needs_secret": {"kind":"provider","name":"anthropic"}, "why": "..."}], "done": false}`. Anything else is shown as a message and runs nothing.

**Allowlist in code** (`internal/app/assist_allow.go`). A table of command paths, each with its allowed flags (name, short form, takes a value), a positional-argument range and a risk. Parsing is strict and our own: single-dash tokens must be a listed short flag, `--` is refused, `--flag=value` is split, an unlisted flag or command is refused with the reason (which is also fed back to the model). Allowed: `agent create|list|show|start|stop|delete`, `role create|update|list|show|add|remove|delete`, `bind`, `unbind`, `perms`, `catalog`, `who`, `unused`, `module list|info`, `config show|set|unset`, `doctor`, `audit`, `whoami`, `team list`, `provider list`, `orphan list`, `sync`. Everything else is refused, notably `agent-run`, `heartbeat`, `join`, `serve`, `tui`, `assist`, `run`, `creds`, `launch`, `secret *`, `provider set|remove`, `team add|remove`, `keygen`, `init`, `--yes/-y`, `--json` is allowed. Flags that smuggle code, files, hosts or secrets are refused on the commands that have them: `--cmd`, `--arg`, `--env`, `--base-url`, `--spec-file`, `--workdir`, `--agentctl-binary`, `--container-user`, `--access full`. `config set` is a per-key allow-list (see Review and fixes 1; the first design used a deny-list and was bypassable). Every argument is also refused if it contains a stored secret value or looks like a key (`sk-`, `ghp_`, `github_pat_`, `AKIA...`, PEM blocks, `Bearer ...`), so a model that somehow learned a secret cannot pass it to a command.

**No shell, in-process.** An approved step runs through `cli.NewRoot()` with `SetArgs`, output captured, stdin empty. It never goes through `sh`. `app` cannot import `cli`, so `cli` registers the runner (`app.AssistRunner`), the doctor report (`app.AssistDoctor`) the same way `TUIFunc` is set. `--yes` is added by agentctl only for steps the user confirmed (the extra modal), never accepted from the model.

**Approval per step.** The loop is a state machine in `app` (`AssistSession`): `Ask` returns a turn with steps; each step is `Checked` (allowlist) and then waits for the front end to `Approve`, `Skip`, `Edit` (new argv, validated again) or `Stop`. Steps with risk "confirm" (delete, unbind, role remove, config unset, bind, agent start, sync without `--check`) need a second confirmation. The step's output (capped at 4 KB, redacted) goes back to the model on the next turn. At most 20 steps per session, 6 turns without a runnable step end it.

**Secrets never reach the model.** Context sent: `agentctl.yaml` with values of secret-looking keys redacted, agent names, kinds, runtimes and status (no ids of tokens), role names, modules and descriptions, bindings, the module list, `agentctl doctor` output, whether each provider key and secret is "set" or "not set", and the allowlisted command reference (generated from the allowlist table). Everything is passed through `Redact`, which also removes every stored secret value, provider key and environment variable whose name has KEY/TOKEN/SECRET/PASSWORD. Step output is redacted the same way. When a step needs a secret the model returns `needs_secret`; agentctl opens a masked field (TUI) or a hidden prompt (CLI) and stores it with the same code as `provider set`. The value is never echoed, logged or sent back; the model is told only "set".

**Show what is sent.** `AssistSession.Preview` returns the exact system prompt and context. The TUI shows a summary and expands it with `tab` before the first request; the CLI prints the summary and asks to send (`--show-context` prints it all, `--yes` skips the question, a non-terminal never runs steps: it prints the proposals only).

**Backends** (see Review and fixes for the final claude flags; `internal/app/assist_backend.go`, `--backend auto|claude|codex|anthropic|openai|openrouter`; auto takes the first available: claude on PATH, codex on PATH, then a provider key in the order anthropic, openai, openrouter).
- claude: `claude -p --output-format json --setting-sources user --tools "" --permission-mode dontAsk --no-session-persistence`, prompt on stdin, run in an empty temp dir. Flags checked against `claude --help` on this machine.
- codex (opt-in, see Review and fixes 8): `codex exec --skip-git-repo-check --sandbox read-only --ephemeral --output-last-message FILE -` in an empty temp dir. Codex is not installed here, so these flags follow the docs from memory and cannot be verified (same note as `internal/agentrun/codex.go`); they all live in `codexAssistArgs`.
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
- Security review (rv27) and fixes, each with a regression test (`assist_review_test.go`, `cli/assist_test.go`, `tui/assist_test.go`):
  1. **config set was a deny-list** (`modules.kubernetes.server`, `insecure`, `context`, `aws.trust_principal`, `profile`, `accounts`, `runtime.docker_image`, `runtime.default` all passed). Now a per-key allow-list. Decided from the module code: `modules.aws.region` (a region name; the module only uses it to pick the STS/IAM endpoint host), `modules.gcp.project` (project id), `clock_in.interval` and `clock_in.token_grace` (durations, validated by `config set`). Nothing else: the kubernetes `server`/`token*`/`insecure`/`context`/`kubeconfig`/`ca_file`, aws `profile`/`trust_principal`/`accounts`/`*_arn`/`endpoint`/`role_prefix`, github `api_url`/`*_secret`, all `*_endpoint`, `*_env`, `runtime.*`, `control.*`, `tui.*`, `name` can redirect credentials or trust or run code. Values match strict patterns. `config unset` only for the same keys. The refusal points to Settings (S) or `agentctl config set`.
  2. **Refused outright:** `provider list` and every secret/provider command, `bind --adopt`, `agent create --task|--image|--cmd|--arg|--env`, plus team, module trust, agent enroll/rotate-token/revoke, launch (never listed). `agent start` and roles with administrator or wildcard grants (`*`, Administrator, cluster-admin, roles/owner|editor, admin) are HIGH RISK with a specific warning; the bind confirmation shows the role spec, the start confirmation shows the command or the managed task and image (`AssistSession.Explain`). Generic text replaced by per-command warnings.
  3. **`--dry-run` downgrade:** `bind --dry-run --dry-run=false` skipped the second confirmation (pflag lets the last win). Now repeated flags (except `--set/--unset/--label`) and any explicit switch value are refused, the risk uses the parsed flags, and the line is also parsed with a fresh copy of the real cobra command (`app.AssistCobraParse`): flags and positionals must match ours or the step is refused.
  4. **Display spoofing:** argv, `why` and the message are refused if they contain Cc (C0, DEL, C1, ESC, newline), Cf (bidi, zero width), Zl, Zp or invalid UTF-8; refused text is shown escaped (`Printable`). The TUI wraps the full command instead of truncating; `enter` no longer approves (only `y`), and the second-confirmation keys are `r`/`n` so a held `y` cannot confirm.
  5. **claude backend** was not tool-free: `--setting-sources user` still loaded user MCP servers, hooks, plugins and skills, and the whole environment leaked. Now `--setting-sources ""`, `--tools ""`, `--strict-mcp-config --mcp-config '{"mcpServers":{}}'`, `--disable-slash-commands`, `--permission-mode dontAsk`, `--no-session-persistence`, empty temp cwd, and an allow-listed environment (PATH, HOME, locale/temp, proxy and CA, `ANTHROPIC_*`/`CLAUDE_CODE_OAUTH_TOKEN`/`CLAUDE_CONFIG_DIR`). Verified against `claude --help` (2.1.346): every flag above exists; `claude --setting-sources "" ... --version` parses, `--setting-sources bogus` is rejected, so the empty value is the "none" source. `--bare` was not used: it stops the OAuth login. Not run against the real API (no real calls in tests).
  6. **Redaction:** step output is redacted by key (YAML, JSON and `K=V` lines whose key looks like a credential) as well as by value; the known values now include credentials in `agentctl.yaml` modules, the operator token, agent control and join token files and the TLS key.
  7. **needs_secret** no longer overwrites a stored secret: `SetSecret` needs `replace=true`, which the CLI and TUI only pass after a separate question that says it will REPLACE the existing one. The turn caps: the plan said "6 turns without a runnable step end it" but only 25 model calls were enforced; code now has both (`assistIdleTurns = 6`, `assistMaxTurns = 25`).
  8. **codex (user decision, 2026-12-14): opt-in with a warning.** `--backend auto` and the TUI never pick it. `--backend codex` (or `b` in the TUI review screen) shows "Codex's read-only sandbox can still read any file your user can (your agentctl identity, ~/.aws, ~/.ssh) and send it to OpenAI if something in the workspace tricks it. Claude and the API-key backends cannot read files." and needs an explicit yes every session; without a terminal it also needs `--allow-file-access`, or it fails. It runs in an empty temp cwd with an allow-listed environment (`codexEnv`). Tests: auto never picks codex, refused without confirmation, the flag works without a terminal, a terminal asks even with the flag.
  9. **Windows CI (claude/codex environment).** `claudeEnvFiltered` compared variable names case-sensitively and only knew POSIX names. On Windows names are case-insensitive (`os.Environ` can return `Path`), and a CLI needs more than PATH and HOME to run and find its login. Fix: names are matched case-insensitively on Windows only (`envKept`), and on Windows only these are added (each one needed, nothing else): `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH` (the home directory, where claude and codex look for the login), `APPDATA`, `LOCALAPPDATA` (login and settings), `SYSTEMROOT`, `SYSTEMDRIVE`, `WINDIR` (many Windows programs fail to start without them), `TEMP`, `TMP` (the temp dir), `PATHEXT` (finds `.cmd` shims such as `claude.cmd`), `COMSPEC` (what those shims run through). The test is platform-aware (`envHas` compares names case-insensitively on Windows, and sets the Windows variables the machine lacks) and still asserts that AWS_*, GITHUB_TOKEN, AGENTCTL_* and KUBE_TOKEN never reach either process. Checked with `GOOS=windows go vet ./...` and `GOOS=windows go test -c ./internal/app/`; the Windows run itself is CI's.
  Nits: the audit entry says when a step ran with `--yes` after confirmation; a leftover no-op in the CLI secret prompt was removed.
- The assistant help rows broke the registry's pinned help test, so the screen has no `?` rows; keys are in `docs/tui.md` and the footer.

## Verification

- Tests: allowlist (allowed, refused, secrets in args, risk, flags exist on the real cobra commands), session (nothing runs unapproved, refused steps cannot be executed, request bodies contain no secrets, audit), httptest anthropic request body, fake `claude` and `codex` scripts on a temp PATH (args, stdin, env, cwd), CLI interactive/no-terminal/secret flows, TUI key-driven happy, skip/edit/stop, error and masked-secret paths. No real LLM or CLI is called.
- Gates: gofmt, vet on linux/windows/darwin, `make lint`, codemap, reference regenerated, `go test -race ./...`.
- tmux walkthrough with a fake `claude`, temp identity: `A`, request, send, `y` created the agent, the refused `secret set` was shown, `assist.run` is in the audit log.
- Not verified: the codex flags (codex not installed), real claude output (flags checked with `claude --help` only), real provider calls.

## Follow-ups

- None for the form: after rebasing onto #25 and #26 the TUI uses #25's `addSecret` and `setKeyForm` (provider keys) and the assistant is in the command palette as "Assistant: ask AI to help set up" (key `A`). `doctor` moved to `app.RunDoctor`, which the assistant's context now calls. The allowlist, the in-process runner and every refusal (team, module trust, secret, provider, agent enroll) were re-checked after the move: `TestAssistAllowlistMatchesCobra` and the review regression tests pass.
