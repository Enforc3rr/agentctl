# 0020: Make the project easy for agents to pick up

- **PR:** #20 (branch `agent-onboarding`)
- **Status:** merged (2026-12-14)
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
- [x] 12. Independent review; fixes; CI green on all jobs.

## Out of scope

Phase 3 (Docker and remote agents over TLS): next, on its own branch and plan. No behaviour changes to the CLI, TUI or modules in this PR.

## Review and fixes

Reviewed by a cold-start agent that cloned the branch and used only the docs (setup, CLI, headless TUI, scaffold a module, answer "where is X" from the code map, spot-check plans 0004, 0012, 0018).

- **Blocker: the fakecloud recipe in AGENTS.md failed as written.** `role create` errored "no project" and `bind` "no credentials": the GCP config keys (`modules.gcp.project`, `modules.gcp.access_token_env`, endpoint) were only in `scripts/demo.sh`. Fixed: a complete, copy-pasteable block (fakecloud in the background by PID, config, role create, bind, list, kill by PID), run end to end from the extracted doc.
- AGENTS.md documented `agentctl roles --json`, which prints group help: now `role list --json`; every documented command was checked with `--help`. TUI keys (`R` roles, `Enter` detail, `Esc` back) added; `make codemap` used consistently.
- "NNNN is the PR number" was circular before a PR exists: docs now give the draft-PR route and the next-free-number route.
- CI `plan` job accepted any plan edit (even an old plan) and required plans for test-only changes: it now triggers only on non-test `*.go` files and requires `docs/plans/<PR number, 4 digits>-*.md`, naming the expected file on failure. Logic checked on six file lists.
- The scaffold did not create the strict fake the docs require, and left `codemap-check` stale: `tools/newmodule` now writes `internal/fakes/NAME.go` plus a test, and its next steps say how to wire it into `cmd/fakecloud` and end with `make codemap`.
- CI on Windows: the new scaffold tests failed on CRLF checkouts (template drift check and a gofmt check that also scanned copied repo files). Templates are now normalised to LF when read, the drift test ignores line endings, and the gofmt check covers only scaffolded files.
- CI on Ubuntu: `TestRunCommandTimeoutKillsGrandchild` (from #15) failed once in 1s with "grandchild survived". The test helper `gone` checked twice; a process being torn down read as gone (zombie) and then as alive. Both process-exit tests now decide once per process inside the wait loop. Test-only change; the code under test was correct.
- Commit ids in plan review sections that are not on `main` did not resolve in a fresh clone: 22 ids across 14 plans are now marked "(PR branch commit)".

## Verification

- `gofmt -l .` clean; `go vet ./...` on linux, windows, darwin; `go test -race ./...` (includes `tools/codemap` determinism and staleness tests, `tools/newmodule` tests and a check that the plugin template matches `examples/modules/go-plugin`).
- `make setup` from an empty `bin/` (about 9s, twice, idempotent); `make demo` against fakecloud.
- Headless TUI recipe run in a private tmux server (open, roles, back, capture, quit).
- Scaffolds `zzdemo` (built-in) and a plugin built and tested in a temp copy of the repo, then `make codemap` made `codemap-check` pass.
- Cold-start review in a fresh clone answered "where is X" questions from `docs/codemap.md` and `docs/architecture.md` correctly.
- Not verified: the CI `plan` job on a fork PR (logic reviewed and simulated locally only).

## Follow-ups

- Phase 3: Docker and remote agents over TLS, on its own branch and plan.
- Scaffolded fakes are not wired into `cmd/fakecloud` automatically; the scaffold prints the steps.
