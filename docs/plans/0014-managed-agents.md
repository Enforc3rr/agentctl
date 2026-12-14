# 0014: managed agents (launch Claude Code and Codex under agentctl)

- **PR:** #14 (branch `managed-agents`)
- **Status:** merged (00e76b2, 2026-12-13)
- **Area:** `internal/agentrun`, `internal/model/managed.go`, `internal/cli/managed.go`, `internal/app/app.go`, `internal/workspace`, `internal/tui`, `docs/managed-agents.md`

## Goal

Until now an agent was a process the operator started and wired to `heartbeat` and `inbox` by hand. This PR lets agentctl launch and run the agent: `agentctl launch NAME --kind claude-code|codex` creates, binds roles to and starts an agent that clocks in, takes chat messages as turns of the Claude Code or Codex CLI, and replies. Part B of this work (the built-in BYOK loop) is 0015.

## Design

- **Supervisor.** A hidden `agentctl agent-run AGENT_ID` command (`internal/cli/managed.go`, `agentRunCmd`; loop in `internal/agentrun/supervisor.go`) is started detached by the local runtime. It sends heartbeats, long-polls `recv`, runs each message through a `Driver`, and calls `send`. It needs no workspace access: `agent start` writes a non-secret `managed.json` (`launchFile` in `internal/agentrun/driver.go`, `WriteLaunch`/`ReadLaunch`) into the agent folder and passes `AGENTCTL_AGENT_DIR` plus the control environment. The binary path is computed at start and never stored.
- **Drivers.** `Driver` interface and `Register`/`New` in `driver.go`. `claude.go` runs `claude -p --output-format json` per turn and resumes the stored session (`session-id` file in the agent folder; `--session-id` for a new one, `--resume` after). `codex.go` runs `codex exec ... -` with the prompt on stdin and resumes by the thread id it printed, never `resume --last`.
- **Access levels** `read`, `edit` (default), `full` (`model.AccessRead` etc., `--access`), mapped to CLI flags in `claudeArgs` and `codexArgs`. Cloud permissions still come only from the bound roles.
- **Provider keys.** `agentctl provider set|list|remove anthropic|openai|openrouter` stores keys in the encrypted state as `State.Secrets["provider/<name>"]`, hidden from modules (`Env.Secret` refuses them). The key reaches only the supervisor's environment, never argv, files, logs or `--json`.
- **Child environment.** `ChildEnv` drops every `AGENTCTL_*` variable so a tool the CLI runs cannot read the chat.
- **State format 3.** `model.ManagedSpec` is stored on the agent, so older builds must refuse the file instead of dropping the spec. The version is bumped only when a managed agent exists (`internal/workspace/workspace.go`).
- **An agent is managed only when it has a `managed` spec** (`launch`, kind `codex` or `byok`, or any managed flag). A plain `--kind claude-code --cmd ...` agent stays ordinary.
- **Process handling.** The child runs in its own process group (`proc_unix.go`, `Setpgid`); the supervisor kills that group on stop (`taskkill /T` on Windows). `agent stop` kills the supervisor.
- **Flags** on `launch` and `agent create`: `--kind`, `--role` (repeatable), `--task`, `--access`, `--model`, `--provider`, `--base-url`, `--workdir`, `--arg` (repeatable).

## Items

- [x] 1. `internal/model/managed.go`: `ManagedSpec`, access and provider constants, validation; `model.go` carries it on `Agent`.
- [x] 2. `internal/agentrun/driver.go`: `Driver`, registry, `Preflight` (checks binary and key, builds the key environment), `WriteLaunch`/`ReadLaunch`, `ChildEnv`, session store.
- [x] 3. `internal/agentrun/claude.go` and `codex.go` with the flag builders.
- [x] 4. `internal/agentrun/supervisor.go`: heartbeats, long-poll, turn handling, reply cut at 15000 bytes (UTF-8 safe), reply spool.
- [x] 5. `proc_unix.go` and `proc_windows.go`: process group start and kill.
- [x] 6. `internal/cli/managed.go`: `launch`, `agent-run`, `provider set|list|remove` (`--key-stdin`, `--from-env`), `warnArgs`, `checkManagedTools` used by `doctor`.
- [x] 7. `internal/app/app.go`: start path writes `managed.json`, passes the key to the supervisor only; `Env.Secret` hides `provider/*`.
- [x] 8. `workspace.go`: state format 3 only when needed.
- [x] 9. TUI: create form (`internal/tui/create.go`) and detail screen; `agent show` and `doctor` updated.
- [x] 10. Docs: new `docs/managed-agents.md`; README, `docs/cli.md`, `docs/chat.md`, `docs/team-and-security.md`, reference pages.
- [x] 11. Review fixes and macOS CI fixes (below).

## Out of scope

- The built-in BYOK driver (0015).
- Docker and remote managed agents: the local runtime only. Docker is the real isolation fix and belongs to Phase 3.
- Streaming (0019).

## Review and fixes

One blocker, eight should-fix items, a test critique and nits. Fixed in `d8398bf` (PR branch commit).

Blocker:

1. `read` access passed a bare `--allowedTools=Read`, which pre-approves reading any path. The agent could read the age identity file, `.agentctl/operator-token`, every agent's `control-token` and `~/.ssh`, defeating the `AGENTCTL_*` stripping and letting it answer chat as the operator. It also set no permission mode, so settings in `~/.claude` or a cloned repo's `.claude/settings.json` could widen access. Fix: `--restricted --tools=Read,Grep,Glob --permission-mode dontAsk` with `Read(//workdir/**)`, `--setting-sources user` on every call, and a workdir that may not touch `.agentctl`.

Should-fix:

2. Stop did not reliably kill the child on macOS and Windows, leaving tool grandchildren (and on Windows a running `full` turn). Fix: the supervisor kills the child's process group itself on SIGTERM (`taskkill /T` on Windows).
3. A pruned session made every turn fail until `session-id` was deleted. Fix: on an unknown-session error the id is cleared and the turn retried once, since nothing ran yet.
4. Replies were dropped after about 31 s without `serve`, after the turn's side effects had happened. Fix: replies are spooled to `reply-spool.jsonl` and flushed when `serve` returns.
5. Codex flags used a deprecated `--full-auto`, possibly the wrong key variable, and a `resume --last` fallback that could attach to another session. Fix: non-deprecated sandbox flags, resume only by captured thread id. The flags themselves are still unverified (see Verification).
6. The provider key was visible to every tool the agent runs in `edit` or `full`. Fix: documented plainly in `docs/managed-agents.md`; no technical change.
7. State format 3 was written unconditionally and locked out older builds. Fix: only when a managed agent exists.
8. Regression: `agent create x --kind codex -- codex ...` and `--kind byok` stopped working as plain labels. Fix: `--kind codex|byok --cmd` stays a plain agent.
9. Tests compared flag builders to a copy of themselves and never ran the real `agent-run`. Fix: literal-argv tests, a grandchild kill test, and an end-to-end test with the real binary (`internal/cli/managed_e2e_test.go`).
10. Nits: `--arg` can undo the access level (now warns on `--dangerously*`, `--permission-mode`, `--sandbox`); other nits listed by the reviewer (task cut at 80 bytes can split a rune, a killed turn loses its new session id, `secret set provider/x` skips provider validation, `provider list --json` shows the last 4 key characters) I could not confirm as fixed from the PR text; the last is documented behaviour.

CI failures, macOS, fixed in `d9c8f76` (PR branch commit):

11. `TestStartManagedClaudeKeyHandling` failed with "env lacks AGENTCTL_AGENT_TOKEN= / AGENTCTL_CONTROL_URL=". `t.TempDir()` on macOS is too long for a Unix socket path (104 bytes), so no control environment was issued. Fix: tests use `os.MkdirTemp("", "ac")`.
12. `TestSupervisorSpoolsRepliesWhileServeIsDown` failed with "spool not emptied", a race in the test's assertion. Fixed in the same commit.

## Verification

- gofmt, vet, `go test -race ./...`, Windows build. The reviewer ran the real binary with a fake `claude` on PATH: `agent stop` killed the supervisor, claude and grandchildren on Linux; restart resumed the session; starting while `serve` was down logged once and recovered; the key was absent from argv, workspace files, logs, `provider list`, `--json` and audit. The claude flags exist in claude 2.1.346 per the reviewer.
- Not verified: the Codex flags (Codex was not installed on the build box; they all sit in `codexArgs`); the claude `Read(//workdir/**)` rule semantics against the real API (checked as command-line shape only); Windows process-tree kill beyond CI.

## Follow-ups

- Codex flags need a check against a real install; `docs/managed-agents.md` says so.
- If the supervisor itself is SIGKILLed (the last resort of `agent stop`) the child group is orphaned (documented).
- Process isolation is not a security boundary in `edit` and `full`; Docker for managed agents (Phase 3) is the real fix.
