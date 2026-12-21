# 0045: Module command sets for managed agents

- **PR:** #45 (branch `commands`)
- **Status:** in progress
- **Area:** `internal/module`, `internal/modules/gcp`, `internal/agentrun`, `internal/app`, `internal/cli`, `internal/tui`, docs

## Goal

A managed agent at `read` or `edit` access has no shell, so it cannot run `gcloud`; `full` allows everything. A module can now offer named sets of commands, the operator ticks the ones an agent may run, and anything else is refused. GCP is the first module.

## Design

- **agentctl runs the commands, not a shell.** The agent gets one tool, `run_command`, that takes an argument list. For claude-code and codex it is a small MCP server in the agentctl binary; for byok it is the same function. Text patterns such as claude's `Bash(gcloud *)` were rejected: they filter what is sent to a real shell.
- **Each module describes its own sets**: program, exact subcommand, allowed flags and values. Unknown flags are refused. The host never switches on a module name.
- **Commands use the agent's own cloud access.** The module supplies the environment from the agent's bound role and never falls back to the operator's login.
- **The ticked sets are in the encrypted state.** The host resolves them at start and the agent cannot change them at `read` or `edit` access.
- **Every call is in the transcript**, refused ones included.

## Items

- [ ] 1. Contract, validation and plugin capability
- [ ] 2. Rule checking and running without a shell
- [ ] 3. The tool for claude-code, codex and byok
- [ ] 4. GCP command sets and environment
- [ ] 5. State, CLI and agent page
- [ ] 6. Older problems: credentials folder and agent.log through safefs, token lock on stop
- [ ] 7. Docs and tests

## Out of scope

The question in the AI panel (#47), other modules' command sets, alerts (#46).

## Review and fixes

## Verification

## Follow-ups
