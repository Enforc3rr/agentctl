# 0015: BYOK agents (built-in agent loop for Anthropic, OpenAI and OpenRouter)

- **PR:** #15 (branch `byok-driver`)
- **Status:** merged (e4e8427, 2026-12-13)
- **Area:** `internal/agentrun/byok*.go`, `internal/agentrun/driver.go`, `internal/model/managed.go`, `internal/cli/managed.go`, `internal/tui/create.go`, `docs/managed-agents.md`

## Goal

Part B of managed agents (0014). For people with an API key but no Claude Code or Codex install, `--kind byok` runs a small agent loop inside the `agent-run` supervisor, using the key stored with `agentctl provider set`. The agent gets file tools and, at `full` access, a shell, with the agent's bound cloud credentials.

## Design

- **Providers** (`internal/agentrun/byok_provider.go`): the Anthropic Messages API (default model `DefaultAnthropicModel = "claude-opus-5-5"`) and one OpenAI-compatible Chat Completions client for OpenAI and OpenRouter, where `--model` is required. `--base-url` selects a compatible endpoint (https, or http to loopback only). Retries on 429 and 5xx honour `Retry-After`, capped at 3 minutes in total (`maxRetryTime`).
- **Loop** (`byok.go`): at most 40 model calls per turn (`maxSteps`), history in `history.json` (0600) in the agent folder, trimmed by whole turns at about 200 KB so a tool call is never separated from its result.
- **Tools by access level** (`byok_tools.go`, `toolbox`): `read` gets `read_file`, `list_dir`, `search`; `edit` adds `write_file` and `edit_file`; `full` adds `run_command`. File tools are confined to the workdir at every level, with symlinks resolved (`confine`, `resolveExisting`). `run_command` runs in its own process group (killed on timeout or stop) with the agent's cloud credentials but never `AGENTCTL_*` or the provider key. Tool output is capped at 30 KB.
- **Key handling.** The key arrives as `AGENTCTL_LLM_API_KEY` in the supervisor environment and is removed from the environment of commands the loop runs. Redaction in replies, history, logs and errors is exact-match and best effort.
- **CLI/TUI.** The existing `launch` and `agent create` flags (`--kind byok`, `--provider`, `--model`, `--base-url`) and the TUI create form.

## Items

- [x] 1. `internal/model/managed.go`: `KindBYOK`, provider and base-URL validation (`checkBYOK` in `byok.go`).
- [x] 2. `byok_provider.go`: Anthropic client and OpenAI-compatible client, retry with `Retry-After`, redirect policy.
- [x] 3. `byok_tools.go`: toolbox, path confinement, `read_file`, `list_dir`, `search`, `write_file`, `edit_file`, `run_command`.
- [x] 4. `byok.go`: system prompt, turn loop, history load, save and trim, key redaction, `Preflight` wiring in `driver.go`.
- [x] 5. Platform test helpers: `mkfifo_unix_test.go`, `mkfifo_windows_test.go`.
- [x] 6. Tests: `byok_test.go` (fake provider servers), `agentrun_test.go`, end-to-end `internal/cli/managed_byok_e2e_test.go`.
- [x] 7. `internal/tui/create.go` form fields; README, `docs/managed-agents.md` BYOK section, reference pages.
- [x] 8. Review fixes (below).

## Out of scope

- Streaming provider replies (0019).
- A sandbox: process isolation is not a security boundary (documented).
- Docker and remote agents (Phase 3).

## Review and fixes

Two blockers, seven should-fix items and nits. The review was read-only (nothing was run). Fixed in `68948d2` (PR branch commit).

Blockers:

1. `write_file` and `edit_file` accepted paths under `.git/`, so an `edit` agent could write `.git/hooks/pre-commit` or set `core.fsmonitor` and get code run the next time the user ran git, breaking "edit cannot run commands". Fix: writes are refused under `.git`, `.envrc`, `.vscode`, `.idea`, `.claude`, `.codex`, `.agents` and `.mcp.json`, case-insensitive and after symlink resolution (`protectedPath`, `confineWrite`).
2. A whitespace-only assistant text was stored in `history.json`; Anthropic then answers 400 "text content blocks must contain non-whitespace text" on every later request, so the agent was dead until the file was deleted. Fix: blank assistant text is never stored or sent, and poisoned histories heal on load (`validHistory`).

Should-fix:

3. The exit-status and timeout note was cut off by the 30 KB cap, so the model never saw it. Fix: the suffix survives the cap.
4. `x-api-key` was re-sent on cross-host redirects (Go strips only `Authorization`, `Cookie`, `WWW-Authenticate`). Fix: `CheckRedirect` refuses cross-host and https to http redirects.
5. Key hiding is exact-match: base64 or split copies and `/proc/<ppid>/environ` leak it at `full`. Fix: none technically; the docs state that redaction is best effort and a full-access agent can read the key.
6. After the step cap the history ended on a results message, so the next prompt made two consecutive user messages (rejected by some OpenAI-compatible backends). Fix: the cap ends with a closing assistant message.
7. Refusals (`stop_reason: refusal`, `finish_reason: content_filter`, `message.refusal`) came back as an empty reply. Fix: shown as `(the model refused: ...)` or `(blocked by the provider's content filter)`.
8. History was capped by bytes, not tokens, so a small-context OpenRouter model failed every turn with a context-length 400. Fix: on that error the oldest half of earlier turns is dropped and the call retried once; if it still fails, the docs say to stop the agent and delete `history.json`.
9. `read_file` could hang on a FIFO or growing file, `edit_file` had no size limit. Fix: non-regular files refused, bounded reads.
10. Nits fixed: atomic writes (temp file and rename), synthetic tool-call ids when a backend returns empty or duplicate ones, truncated tool calls (`max_tokens` cut) not executed, retries capped at about 3 minutes instead of up to 40.

CI: no failing run recorded on this branch.

## Verification

- Unit tests and an end-to-end test against fake provider servers; the PR states plainly that request shapes were **not verified against the real Anthropic, OpenAI or OpenRouter APIs**.
- The reviewer ran nothing; each finding came from reading code. I did not re-run the tests for this plan.
- Not verified: behaviour on a real small-context model, Windows file-tool semantics beyond CI.

## Follow-ups

- Verify the request and response shapes against the real providers (still only fake servers).
- At `full` access the key can be read from the supervisor's environment (`/proc/PPID/environ`); passing it through an fd or pipe would close that. Documented, not fixed.
- Hard links inside the workdir that point outside are written through (reviewer nit, not addressed in the PR text).
