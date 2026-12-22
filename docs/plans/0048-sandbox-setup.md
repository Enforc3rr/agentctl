# 0048: The panel sets up the sandbox itself

- **PR:** #48 (branch `sandbox-setup`)
- **Status:** in progress
- **Area:** `internal/app`, `internal/runtime`, `internal/cli`, `internal/tui`, `examples/docker`, `docs`

## Goal

The AI panel's review must never show an error for something agentctl can set up (a missing image, the container listener, Claude sign-in, Docker not running). Each becomes a setup step that runs after ctrl+s, before any role or agent is created. Images get much smaller: only the harness and the tools the agent's commands need.

## Design

See the brief for #48. Details are filled in per item below.

## Items

- [ ] 1. Slim generated images (harness + tools by id, content-hash tag)
- [ ] 2. EnsureImage with progress, used by planner, form, launch, agent start
- [ ] 3. Docker states (missing, stopped, no permission) and the fix flow
- [ ] 4. Listener as a setup step
- [ ] 5. Claude sign-in (token or API key) and CLI way to store it
- [ ] 6. Planner setup steps with structured progress
- [ ] 7. Review text wrapping and finalInstructions fix

## Out of scope

GCP account discovery (#49); schedule, commands and alert lines in the panel (#50).

## Review and fixes

## Verification

## Deviations

## Follow-ups
