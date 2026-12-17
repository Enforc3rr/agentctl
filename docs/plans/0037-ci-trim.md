# 0037: Faster PR CI: macOS on main only, flaky handover test

- **PR:** #37 (branch `ci-trim`)
- **Status:** merged (2026-12-17)
- **Area:** `.github/workflows/ci.yml`, `internal/app/serve_test.go`, `docs/testing.md`, `AGENTS.md`

## Goal

Prateek asked whether CI could run on his VPS instead of GitHub. It can't help: the delays came from GitHub having no free macOS runners (jobs cancelled and re-run, 3 attempts for one merge on 2026-12-16), the VPS is 1 CPU and 3 GB and only replaces Linux, and a self-hosted runner on a public repo would let fork PRs run code on the box that holds his vault and tokens. He chose to trim CI on GitHub instead.

## Design

- Pull requests run `test` on Linux and Windows and `install-script` on Linux. Pushes to main run the full matrix with macOS. The release process already waits for main CI to pass before tagging, so macOS is still checked before every release.
- `concurrency` cancels an older PR run when a newer commit is pushed. Main pushes are grouped by commit, so they are never cancelled.
- `TestHandOverKeepsSocketAvailable` allowed a 500ms socket gap during the serve handover, and loaded runners showed up to ~715ms on a working handover (it flaked in 3 runs). It now allows 2s: a broken handover leaves the socket gone for seconds, so it still catches that.

## Items

- [x] 1. PR matrix without macOS; full matrix on main.
- [x] 2. Cancel superseded PR runs.
- [x] 3. Handover gap budget 2s, with the reason in a comment.
- [x] 4. docs/testing.md and AGENTS.md say where macOS runs.

## Out of scope

A self-hosted runner (rejected: no macOS, small VPS, fork-PR risk on a public repo).

## Review and fixes

## Verification

The workflow parses as YAML; `go test ./internal/app -run TestHandOverKeepsSocketAvailable` passes. This PR's own CI shows the trimmed matrix, and the push to main after merge shows the full one.

## Follow-ups

A macOS-only break now surfaces after merge on main; fix forward if it happens.
