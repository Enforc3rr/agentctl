# 0036: Role creation text fixes found in the v0.3.6 smoke test

- **PR:** #36 (branch `polish-36`)
- **Status:** merged (2026-12-16)
- **Area:** `internal/tui/create.go`, `internal/tui/rolebuilder_view.go`

## Goal

Driving the real binary through the new flow (new agent, tick AWS, "+ New AWS role…", fill, save) before tagging v0.3.6 showed two text bugs.

## Design

- After a role is created from the new-agent wizard, the toast said "Bind it from an agent's detail screen with b", which was wrong (the role is already ticked) and used the old word. It now says "It is ticked for the new agent." when the role form was opened by the wizard, and "Give it to an agent from the agent's page (b)." otherwise.
- The empty AI chat hint wrapped, and only its first line showed ("…I fill in the form, e.g."). It is now one short sentence; the example stays in the input's placeholder.

## Items

- [x] 1. Toast text depends on whether the wizard opened the form.
- [x] 2. Shorter chat hint.
- [x] 3. Tests: `TestWizardNewRoleThroughGuidedForm` checks the toast; the roles-screen test checks the new wording.

## Out of scope

## Review and fixes

## Verification

`go test ./internal/tui`, plus the smoke test in a private tmux server with a temp workspace.

## Follow-ups
