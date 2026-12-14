# 0020: Make the project easy for agents to pick up

- **PR:** #20 (branch `agent-onboarding`)
- **Status:** in progress
- **Area:** `AGENTS.md`, `CLAUDE.md`, `docs/plans/`, `docs/architecture.md`, `docs/codemap.md`, `docs/for-agents.md`, `tools/codemap`, `tools/newmodule`, `scripts/dev-setup.sh`, `Makefile`, `.github/`, package doc comments

## Goal

Before Phase 3 (Docker and remote agents) starts, make agentctl something another agent (Claude Code, Codex, any coding agent) or a new contributor can pick up cold: set it up, build and test it, drive the CLI and TUI without a human, add a module, and find their way around the code quickly. Every PR now carries an implementation plan, and the earlier PRs (and the Phase 1 foundation) get retrospective plans broken into items, so the reasoning behind the code is written down in the repo, not only in review threads.

## Design

- **One entry point:** `AGENTS.md` at the root (read by most coding agents); `CLAUDE.md` imports it with `@AGENTS.md` so Claude Code loads the same text. Longer recipes live in `docs/for-agents.md`.
- **Plans as project memory:** `docs/plans/NNNN-slug.md`, `NNNN` = PR number, `0000` = Phase 1. Fixed template (`docs/plans/TEMPLATE.md`): goal, design, items checklist, out of scope, review and fixes (with failure scenarios), verification, follow-ups. CI job `plan` fails a PR that changes `*.go` without adding or changing a plan.
- **Navigation:** `docs/architecture.md` (layers, flows with function names, on-disk files, locking, invariants) and a generated `docs/codemap.md` (`tools/codemap`: per-package exported API plus a "where is X" index from CLI command to file, protocol message to handler, module to package, agent kind to driver). Generated with the standard library only; CI job `codemap` fails when it is stale (`make codemap` regenerates). Every package gets a doc comment, which also feeds the code map.
- **Easy modules:** `tools/newmodule` scaffolds a built-in module (code, registration, strict fake, tests, docs page) or, with `-plugin`, an out-of-tree plugin; `make new-module NAME=x [PLUGIN=1]`.
- **Easy setup:** `scripts/dev-setup.sh` (`make setup`) checks Go, builds, and runs a smoke test in a throwaway workspace; `AGENTS.md` documents non-interactive CLI use (`--json`, `--yes`, temp identity, fakecloud) and headless TUI testing in a private tmux server.
- Work split across four parallel builders with disjoint file ownership; the maintainer session integrates, reviews and commits.

## Items

- [x] 1. Plan format: `docs/plans/README.md` (rules and index) and `TEMPLATE.md`.
- [x] 2. Retrospective plans `0000`–`0009`.
- [x] 3. Retrospective plans `0010`–`0019`.
- [x] 4. `AGENTS.md`, `CLAUDE.md`, `docs/for-agents.md`, PR template, CONTRIBUTING and testing docs.
- [x] 5. `scripts/dev-setup.sh` and Makefile targets `setup`, `codemap`, `codemap-check`, `new-module`, `help`.
- [x] 6. Package doc comments for every package.
- [x] 7. `tools/codemap` with tests; generated `docs/codemap.md`.
- [x] 8. `tools/newmodule` with tests; scaffold proven to build and test, then removed.
- [x] 9. `docs/architecture.md`.
- [x] 10. CI jobs `codemap` and `plan`.
- [x] 11. Plan index filled in `docs/plans/README.md`.
- [ ] 12. Independent review; fixes; CI green on all jobs.

## Out of scope

Phase 3 (Docker and remote agents over TLS): next, on its own branch and plan. No behaviour changes to the CLI, TUI or modules in this PR.

## Review and fixes

(filled in after review)

## Verification

(filled in after integration)

## Follow-ups

(filled in at merge)
