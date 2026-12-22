# 0048: The panel sets up the sandbox itself

- **PR:** #48 (branch `sandbox-setup`)
- **Status:** ready for review
- **Area:** `internal/app`, `internal/runtime`, `internal/cli`, `internal/tui`, `examples/docker`, `docs`

## Goal

The AI panel's review must never show an error for something agentctl can set up (a missing image, the container listener, Claude sign-in, Docker not running). Each becomes a setup step that runs after ctrl+s, before any role or agent is created. Images get much smaller: only the harness and the tools the agent's commands need.

## Design

See the brief for #48. Details are filled in per item below.

## Items

- [x] 1. Slim generated images (harness + tools by id, content-hash tag)
- [x] 2. EnsureImage with progress, used by planner, form, launch, agent start
- [x] 3. Docker states (missing, stopped, no permission) and the fix flow
- [x] 4. Listener as a setup step
- [x] 5. Claude sign-in (token or API key) and CLI way to store it
- [x] 6. Planner setup steps with structured progress
- [x] 7. Review text wrapping and finalInstructions fix

## Out of scope

GCP account discovery (#49); schedule, commands and alert lines in the panel (#50).

## Review and fixes

Self-review found and fixed: a progress throttle that dropped the last build update (replaced by "only when it changed"); a retry after the user fixed Docker changed the step details and so the plan fingerprint ("the plan changed", fixed by keeping the wording a step was first shown with); `--bare` must not be passed to claude because it ignores OAuth (a test guards it).

## Verification

Real Docker on this machine (images removed afterwards): claude-code + gcloud built in about 100 s, 1.17 GB; as a random non-root uid `claude --version` 2.1.347, `gcloud --version` 596.0.1, git works, gsutil and bq absent. Codex alone: 680 MB, `codex --version` 0.177.4. Plain claude-code was not built (estimated about 800 MB). Everything else uses a fake docker and a fake claude; no network, no cloud, no sign-in. Gate results are in the PR description.

## Deviations

- `Planner.Execute` takes `func(PlanProgress)` (structured: state, N of M, label, elapsed) instead of a plain string callback.
- Tool ids come from a new optional `tools` field on module command sets (GCP's three sets say `gcloud`). Unknown ids give a message to use `--image`.
- The legacy `agentctl/<kind>:local` image is not trusted any more; an agent that uses it (or an older content tag) is moved to the current image when it starts. Custom `--image` values are never touched.
- For claude-code in Docker the stored Claude token wins over the API key (never both variables).
- The sign-in question is asked only for Docker agents with nothing stored; a local agent uses the login on the machine.
- The loopback probe for the listener runs only when no Docker bridge address can be bound.
- The planner passes no command sets yet (the panel does that in #50), so the tools list is empty there until then.
- The Windows "start Docker" command uses `%ProgramFiles%\Docker\Docker\Docker Desktop.exe`. The "N of M" total grows as BuildKit prints stages.
- Not verified: macOS, Windows, a real `claude setup-token` and sign-in, the Docker Desktop loopback probe, an arm64 build.

## Follow-ups
